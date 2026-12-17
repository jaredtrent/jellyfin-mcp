package tools_test

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"testing"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func TestTVShows_Seasons_ItemsRouteWithUserID(t *testing.T) {
	const series1ID = "11111111111111111111111111111111"
	var gotEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint == "/Items/"+series1ID {
				return jsonInto(map[string]any{"Id": series1ID, "Name": "Signal Fires", "Type": "Series"}, dest)
			}
			gotEndpoint = endpoint
			gotParams = maps.Clone(params)
			return jsonInto(map[string]any{
				"Items": []map[string]any{
					{
						"Id": "season-1", "Name": "Season 1", "IndexNumber": 1, "ChildCount": 8,
						"LocationType": "Virtual",
						"UserData":     map[string]any{"Played": false, "UnplayedItemCount": 5, "PlayedPercentage": 37.5},
					},
				},
				"TotalRecordCount": 1,
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{
		"action":    "seasons",
		"series_id": series1ID,
	})

	out := structured[jf.TVShowsOutput](t, result)
	if gotEndpoint != "/Items" {
		t.Errorf("endpoint = %q, want /Items", gotEndpoint)
	}
	if got := gotParams.Get("UserId"); got != "test-user-id" {
		t.Errorf("UserId = %q, want test-user-id", got)
	}
	if got := gotParams.Get("ParentId"); got != series1ID {
		t.Errorf("ParentId = %q, want %s", got, series1ID)
	}
	if out.Seasons == nil || len(*out.Seasons) != 1 {
		t.Fatalf("seasons = %+v, want one", out.Seasons)
	}
	s := (*out.Seasons)[0]
	if s.ID != "season-1" || s.SeasonNumber != 1 || s.EpisodeCount != 8 || !s.Missing {
		t.Errorf("seasons[0] = %+v, want season-1, number 1, 8 episodes, missing=true", s)
	}
	if s.Played == nil || *s.Played || s.UnplayedCount == nil || *s.UnplayedCount != 5 || s.PlayedPercent == nil || *s.PlayedPercent != 37.5 {
		t.Errorf("seasons[0] UserData = played=%v unplayed=%v pct=%v", s.Played, s.UnplayedCount, s.PlayedPercent)
	}
	if !hasNote(out.Notes, "Signal Fires") || !hasNote(out.Notes, "isMissing") {
		t.Errorf("expected library-scope note on seasons, got: %v", out.Notes)
	}
	if out.Episodes != nil || out.NextUp != nil {
		t.Errorf("episodes = %v, next_up = %v, want both absent for action seasons", out.Episodes, out.NextUp)
	}
}

func TestTVShows_Episodes_ShowsRouteWithUserID(t *testing.T) {
	const series1ID = "11111111111111111111111111111111"
	type call struct {
		endpoint string
		params   url.Values
	}
	var calls []call
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint == "/Items/"+series1ID {
				return jsonInto(map[string]any{"Id": series1ID, "Name": "Signal Fires", "Type": "Series"}, dest)
			}
			calls = append(calls, call{endpoint, maps.Clone(params)})
			switch {
			case endpoint == "/Items" && params.Get("IncludeItemTypes") == "Season":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "season-unnumbered", "Name": "Extras"},
						{"Id": "season-0", "Name": "Specials", "IndexNumber": 0, "ChildCount": 2},
						{"Id": "season-2", "Name": "Season 2", "IndexNumber": 2, "ChildCount": 6, "UserData": map[string]any{"Played": false, "UnplayedItemCount": 6}},
					},
				}, dest)
			case endpoint == "/Shows/"+series1ID+"/Episodes":
				if params.Get("SeasonId") == "season-0" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "ep-special", "Name": "Pilot Featurette", "Type": "Episode", "ParentIndexNumber": 0, "IndexNumber": 0, "LocationType": "Virtual"},
						},
						"TotalRecordCount": 1,
					}, dest)
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "episode-1", "Name": "Episode A", "Type": "Episode", "ParentIndexNumber": 2, "IndexNumber": 1},
					},
					"TotalRecordCount": 1,
				}, dest)
			}
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{
		"action":        "episodes",
		"series_id":     series1ID,
		"season_number": 2,
	})

	out := structured[jf.TVShowsOutput](t, result)
	if len(calls) != 2 {
		t.Fatalf("got %d calls, want 2 (season lookup, /Shows/{id}/Episodes)", len(calls))
	}
	if calls[0].endpoint != "/Items" || calls[1].endpoint != "/Shows/"+series1ID+"/Episodes" {
		t.Errorf("endpoints = [%q, %q], want [/Items, /Shows/%s/Episodes]", calls[0].endpoint, calls[1].endpoint, series1ID)
	}
	for i, c := range calls {
		if got := c.params.Get("UserId"); got != "test-user-id" {
			t.Errorf("call %d UserId = %q, want test-user-id", i, got)
		}
	}
	if got := calls[1].params.Get("SeasonId"); got != "season-2" {
		t.Errorf("episodes SeasonId = %q, want season-2", got)
	}
	if out.Series == nil || out.Series.ID != series1ID || out.Series.Name != "Signal Fires" {
		t.Errorf("series = %+v, want {id:%s name:Signal Fires}", out.Series, series1ID)
	}
	if out.Episodes == nil || len(*out.Episodes) != 1 {
		t.Fatalf("episodes = %+v, want one", out.Episodes)
	}
	if e := (*out.Episodes)[0]; e.ID != "episode-1" || e.Name != "Episode A" || e.SeasonNumber != 2 || e.EpisodeNumber == nil || *e.EpisodeNumber != 1 || e.EpisodeCode != "S02E01" {
		t.Errorf("episodes[0] = %+v, want Episode A, season 2 episode 1 S02E01", e)
	}
	if !strings.Contains(resultText(t, result), `"played":false`) {
		t.Errorf("expected played:false to remain visible in JSON: %s", resultText(t, result))
	}

	// season_number=0 skips unnumbered season ("Extras") and matches Specials (IndexNumber=0), preserving season_number:0, episode_number:0, and missing:true.
	specRes := callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{
		"action":        "episodes",
		"series_id":     series1ID,
		"season_number": 0,
	})
	specOut := structured[jf.TVShowsOutput](t, specRes)
	if specOut.Episodes == nil || len(*specOut.Episodes) != 1 || (*specOut.Episodes)[0].ID != "ep-special" || !(*specOut.Episodes)[0].Missing {
		t.Fatalf("specials episodes = %+v", specOut.Episodes)
	}
	if (*specOut.Episodes)[0].EpisodeNumber == nil || *(*specOut.Episodes)[0].EpisodeNumber != 0 {
		t.Errorf("expected episode_number=0 preserved on special, got %v", (*specOut.Episodes)[0].EpisodeNumber)
	}
	specJSON := resultText(t, specRes)
	if !strings.Contains(specJSON, `"season_number":0`) || !strings.Contains(specJSON, `"episode_number":0`) {
		t.Errorf("expected season_number:0 and episode_number:0 in Specials output: %s", specJSON)
	}

	// Missing season lists available seasons in library and states isMissing scope.
	missSeason := callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{
		"action":        "episodes",
		"series_id":     series1ID,
		"season_number": 1,
	})
	missTxt := resultText(t, missSeason)
	if !missSeason.IsError || !strings.Contains(missTxt, "Season 2 (6 episodes") || !strings.Contains(missTxt, "isMissing") {
		t.Errorf("missing season error = %s", missTxt)
	}

	// Missing series_id on episodes includes jellyfin_search hint.
	noSeries := callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{"action": "episodes", "season_number": 1})
	if !noSeries.IsError || !strings.Contains(resultText(t, noSeries), "jellyfin_search") {
		t.Errorf("missing series_id error = %s", resultText(t, noSeries))
	}
}

func TestTVShows_AllSeasonsPagingSeasonIDAndEpisodeMetadata(t *testing.T) {
	const (
		seriesID  = "11111111111111111111111111111111"
		season0ID = "00000000000000000000000000000000"
		season3ID = "33333333333333333333333333333333"
		season4ID = "44444444444444444444444444444444"
		wrongSea  = "99999999999999999999999999999999"
	)
	allEps := []map[string]any{
		{
			"Id":                      "ep-0",
			"Name":                    "Prequel Special",
			"Type":                    "Episode",
			"ParentIndexNumber":       0,
			"IndexNumber":             1,
			"AirsBeforeSeasonNumber":  3,
			"AirsBeforeEpisodeNumber": 1,
		},
		{
			"Id":                "ep-301",
			"Name":              "Part One & Two",
			"Type":              "Episode",
			"ParentIndexNumber": 3,
			"IndexNumber":       1,
			"IndexNumberEnd":    2,
			"RunTimeTicks":      int64(27000000000),
			"UserData": map[string]any{
				"Played":                false,
				"IsFavorite":            true,
				"PlayedPercentage":      50.0,
				"PlaybackPositionTicks": int64(13500000000),
				"LastPlayedDate":        "2026-03-10T20:15:00Z",
			},
		},
		{"Id": "ep-303", "Name": "Chapter Three", "Type": "Episode", "ParentIndexNumber": 3, "IndexNumber": 3},
		{"Id": "ep-401", "Name": "New Horizon", "Type": "Episode", "ParentIndexNumber": 4, "IndexNumber": 1},
	}

	var lastParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Items/"+seriesID:
				return jsonInto(map[string]any{"Id": seriesID, "Name": "Starlight", "Type": "Series"}, dest)
			case endpoint == "/Items/"+season3ID:
				return jsonInto(map[string]any{"Id": season3ID, "Name": "Season 3", "Type": "Season"}, dest)
			case endpoint == "/Items" && params.Get("IncludeItemTypes") == "Season":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": season0ID, "Name": "Specials", "IndexNumber": 0, "ChildCount": 1},
						{"Id": season3ID, "Name": "Season 3", "IndexNumber": 3, "ChildCount": 2},
						{"Id": season4ID, "Name": "Season 4", "IndexNumber": 4, "ChildCount": 1},
					},
				}, dest)
			case endpoint == "/Shows/"+seriesID+"/Episodes":
				lastParams = maps.Clone(params)
				filtered := allEps
				if sid := params.Get("SeasonId"); sid != "" {
					switch sid {
					case season0ID:
						filtered = allEps[:1]
					case season3ID:
						filtered = allEps[1:3]
					case season4ID:
						filtered = allEps[3:]
					}
				}
				total := len(filtered)
				start, _ := strconv.Atoi(params.Get("StartIndex"))
				if start > total {
					start = total
				}
				slice := filtered[start:]
				if lim, err := strconv.Atoi(params.Get("Limit")); err == nil && lim > 0 && lim < len(slice) {
					slice = slice[:lim]
				}
				return jsonInto(map[string]any{"Items": slice, "TotalRecordCount": total}, dest)
			}
			return nil
		},
	}

	// 1. Omitted season_number + season_id returns all seasons in one call, paged with limit & start_index.
	page1 := structured[jf.TVShowsOutput](t, callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{
		"action":      "episodes",
		"series_id":   seriesID,
		"limit":       2,
		"start_index": 0,
	}))
	if lastParams.Get("SeasonId") != "" || lastParams.Get("Season") != "" {
		t.Errorf("expected no SeasonId/Season filter for all-seasons call, got %v", lastParams)
	}
	if page1.TotalCount == nil || *page1.TotalCount != 4 || page1.Shown == nil || *page1.Shown != 2 || page1.NextStartIndex == nil || *page1.NextStartIndex != 2 {
		t.Fatalf("page1 counts = total:%v shown:%v next:%v, want 4, 2, 2", page1.TotalCount, page1.Shown, page1.NextStartIndex)
	}
	ep0 := (*page1.Episodes)[0]
	if ep0.AirsBeforeSeason == nil || *ep0.AirsBeforeSeason != 3 || ep0.AirsBeforeEpisode == nil || *ep0.AirsBeforeEpisode != 1 {
		t.Errorf("special airing placement = %+v", ep0)
	}
	ep1 := (*page1.Episodes)[1]
	if ep1.EpisodeNumberEnd == nil || *ep1.EpisodeNumberEnd != 2 || ep1.EpisodeCode != "S03E01-E02" || !ep1.Favorite || ep1.Position != "0:22:30" || ep1.LastPlayed == "" {
		t.Errorf("multi-episode resume metadata = %+v", ep1)
	}

	// 2. season_id selects Season 3 directly; season_id + matching season_number=0 succeeds; conflicting season_number errors.
	bySeasonID := structured[jf.TVShowsOutput](t, callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{
		"action":    "episodes",
		"series_id": seriesID,
		"season_id": season3ID,
	}))
	if bySeasonID.TotalCount == nil || *bySeasonID.TotalCount != 2 || lastParams.Get("SeasonId") != season3ID {
		t.Errorf("by season_id = total:%v SeasonId:%q", bySeasonID.TotalCount, lastParams.Get("SeasonId"))
	}
	matchZero := callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{
		"action":        "episodes",
		"series_id":     seriesID,
		"season_id":     season0ID,
		"season_number": 0,
	})
	if matchZero.IsError {
		t.Errorf("matching season_id + season_number=0 failed: %s", resultText(t, matchZero))
	}

	// 3. Error branches & wrong-type Season 32-hex ID passed as series_id.
	errCases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "season 32-hex ID passed as series_id",
			args: map[string]any{"action": "episodes", "series_id": season3ID},
			want: "is a Season, not a TV series",
		},
		{
			name: "unknown season_id",
			args: map[string]any{"action": "episodes", "series_id": seriesID, "season_id": wrongSea},
			want: "does not match any season",
		},
		{
			name: "conflicting season_id and season_number",
			args: map[string]any{"action": "episodes", "series_id": seriesID, "season_id": season3ID, "season_number": 0},
			want: "Conflicting season_id",
		},
		{
			name: "stray next_up param on episodes",
			args: map[string]any{"action": "episodes", "series_id": seriesID, "enable_rewatching": true},
			want: "apply only to action='next_up'",
		},
		{
			name: "stray season_number on seasons",
			args: map[string]any{"action": "seasons", "series_id": seriesID, "season_number": 3},
			want: "do not apply to action='seasons'",
		},
		{
			name: "stray season_id on next_up",
			args: map[string]any{"action": "next_up", "season_id": season3ID},
			want: "apply only to action='episodes'",
		},
		{
			name: "malformed next_up_date_cutoff",
			args: map[string]any{"action": "next_up", "next_up_date_cutoff": "yesterday"},
			want: "YYYY-MM-DD",
		},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, mc, "", "jellyfin_tv_shows", tc.args)
			if !res.IsError || !strings.Contains(resultText(t, res), tc.want) {
				t.Errorf("got isErr=%v text=%q, want substring %q", res.IsError, resultText(t, res), tc.want)
			}
		})
	}
}

func TestTVShowsAndRecommendations_SharedNextUpFilters(t *testing.T) {
	const (
		tvLibID  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		seriesID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		seasonID = "cccccccccccccccccccccccccccccccc"
	)
	var gotNextUp url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Library/VirtualFolders":
				return jsonInto([]map[string]any{{"ItemId": tvLibID, "Name": "TV Shows", "CollectionType": "tvshows"}}, dest)
			case "/UserViews":
				return jsonInto(map[string]any{
					"Items": []map[string]any{{"Id": tvLibID, "Name": "TV Shows", "CollectionType": "tvshows"}},
				}, dest)
			case "/Shows/NextUp":
				gotNextUp = maps.Clone(params)
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id":                "ep-resume",
							"Name":              "Halfway Point",
							"Type":              "Episode",
							"SeriesId":          seriesID,
							"SeasonId":          seasonID,
							"SeriesName":        "Signal Fires",
							"ParentIndexNumber": 3,
							"IndexNumber":       3,
							"UserData": map[string]any{
								"Played":                false,
								"PlayedPercentage":      48.0,
								"PlaybackPositionTicks": int64(26320000000),
								"LastPlayedDate":        "2026-04-01T19:00:00Z",
							},
						},
						{
							"Id":                "ep-rewatch",
							"Name":              "Pilot",
							"Type":              "Episode",
							"SeriesId":          "dddddddddddddddddddddddddddddddd",
							"SeriesName":        "Completed Drama",
							"ParentIndexNumber": 1,
							"IndexNumber":       1,
							"UserData":          map[string]any{"Played": true},
						},
					},
					"TotalRecordCount": 5,
				}, dest)
			}
			return nil
		},
	}

	args := map[string]any{
		"action":              "next_up",
		"parent_id":           "TV Shows",
		"enable_rewatching":   true,
		"enable_resumable":    true,
		"next_up_date_cutoff": "2026-01-15",
		"start_index":         1,
		"limit":               100,
	}
	tvRes := callTool(t, mc, "", "jellyfin_tv_shows", args)
	tvOut := structured[jf.TVShowsOutput](t, tvRes)
	if gotNextUp.Get("ParentId") != tvLibID || gotNextUp.Get("EnableRewatching") != "true" || gotNextUp.Get("EnableResumable") != "true" || gotNextUp.Get("NextUpDateCutoff") != "2026-01-15" || gotNextUp.Get("StartIndex") != "1" || gotNextUp.Get("Limit") != "100" {
		t.Fatalf("tv_shows NextUp params = %v", gotNextUp)
	}
	if tvOut.NextUp == nil || len(*tvOut.NextUp) != 2 {
		t.Fatalf("tv_shows next_up items = %+v", tvOut.NextUp)
	}
	if first := (*tvOut.NextUp)[0]; first.SeriesID != seriesID || first.SeasonID != seasonID || first.Position != "0:43:52" || first.NextUpState != "in_progress" {
		t.Errorf("first next_up item = %+v", first)
	}
	if second := (*tvOut.NextUp)[1]; second.NextUpState != "rewatch" {
		t.Errorf("second next_up item state = %q, want rewatch", second.NextUpState)
	}
	if tvOut.NextStartIndex == nil || *tvOut.NextStartIndex != 3 {
		t.Errorf("tv_shows paging = next:%v notes:%v", tvOut.NextStartIndex, tvOut.Notes)
	}

	recRes := callTool(t, mc, "", "jellyfin_recommendations", args)
	recOut := structured[jf.RecommendationsOutput](t, recRes)
	if recOut.Items == nil || len(*recOut.Items) != 2 || (*recOut.Items)[0].NextUpState != "in_progress" || (*recOut.Items)[1].NextUpState != "rewatch" {
		t.Errorf("recommendations next_up parity failed: %+v", recOut.Items)
	}
}

func TestTVShows_VerifiesSeriesIDTypeAndFormatsNextUpNotes(t *testing.T) {
	const (
		movieID       = "11111111111111111111111111111111"
		missingID     = "22222222222222222222222222222222"
		seriesID      = "33333333333333333333333333333333"
		otherSeriesID = "44444444444444444444444444444444"
	)

	var nextUpItems []map[string]any
	unplayedCount := 8
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Items/"+movieID:
				return jsonInto(map[string]any{"Id": movieID, "Name": "Copper Tide", "Type": "Movie"}, dest)
			case endpoint == "/Items/"+missingID:
				return &jf.APIError{StatusCode: 404, Body: "not found"}
			case endpoint == "/Items/"+seriesID:
				return jsonInto(map[string]any{
					"Id":       seriesID,
					"Name":     "Signal Fires",
					"Type":     "Series",
					"UserData": map[string]any{"UnplayedItemCount": unplayedCount},
				}, dest)
			case endpoint == "/Items" && params.Get("IncludeItemTypes") == "Series":
				return jsonInto(map[string]any{
					"Items": []map[string]any{{
						"Id":       seriesID,
						"Name":     "Signal Fires",
						"Type":     "Series",
						"UserData": map[string]any{"UnplayedItemCount": unplayedCount},
					}},
					"TotalRecordCount": 1,
				}, dest)
			case endpoint == "/Shows/NextUp":
				return jsonInto(map[string]any{
					"Items":            nextUpItems,
					"TotalRecordCount": len(nextUpItems),
				}, dest)
			}
			return nil
		},
	}

	// Non-Series 32-hex ID fails with item name and actual type across seasons, episodes, and next_up.
	for _, actionArgs := range []map[string]any{
		{"action": "seasons", "series_id": movieID},
		{"action": "episodes", "series_id": movieID, "season_number": 1},
		{"action": "next_up", "series_id": movieID},
	} {
		res := callTool(t, mc, "", "jellyfin_tv_shows", actionArgs)
		text := resultText(t, res)
		if !res.IsError {
			t.Fatalf("%v: expected error for Movie ID, got: %s", actionArgs["action"], text)
		}
		if !strings.Contains(text, "Copper Tide") || !strings.Contains(text, "Movie") || !strings.Contains(text, "not a TV series") {
			t.Errorf("%v: unexpected error text: %s", actionArgs["action"], text)
		}
	}

	// Missing 32-hex ID returns clear not-found error.
	missingRes := callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{"action": "next_up", "series_id": missingID})
	if !missingRes.IsError || !strings.Contains(resultText(t, missingRes), "No TV series has ID") {
		t.Errorf("expected not-found error for missing ID, got: %s", resultText(t, missingRes))
	}

	// next_up filters out other shows, formats SxxEyy, and reports remaining unplayed count.
	nextUpItems = []map[string]any{
		{"Id": "ep-s5e1", "Name": "Chapter One", "Type": "Episode", "SeriesId": seriesID, "SeriesName": "Signal Fires", "ParentIndexNumber": 5, "IndexNumber": 1},
		{"Id": "ep-other", "Name": "Unrelated Pilot", "Type": "Episode", "SeriesId": otherSeriesID, "SeriesName": "Other Show", "ParentIndexNumber": 1, "IndexNumber": 1},
	}
	nextRes := callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{"action": "next_up", "series_id": "Signal Fires"})
	out := structured[jf.TVShowsOutput](t, nextRes)
	if out.NextUp == nil || len(*out.NextUp) != 1 || (*out.NextUp)[0].ID != "ep-s5e1" {
		t.Fatalf("expected only Signal Fires episode in next_up, got %+v", out.NextUp)
	}
	if !hasNote(out.Notes, "Season 5, Episode 1 (S05E01) 'Chapter One'") || !hasNote(out.Notes, "8 unplayed library episodes remain in 'Signal Fires'") {
		t.Errorf("expected S05E01 and remaining unplayed note, got notes=%v", out.Notes)
	}

	// Caught-up empty next_up includes library scope and upcoming pointer.
	nextUpItems = nil
	unplayedCount = 0
	caughtUpOut := structured[jf.TVShowsOutput](t, callTool(t, mc, "", "jellyfin_tv_shows", map[string]any{"action": "next_up", "series_id": seriesID}))
	if caughtUpOut.NextUp == nil || len(*caughtUpOut.NextUp) != 0 {
		t.Fatalf("expected empty next_up, got %+v", caughtUpOut.NextUp)
	}
	if !hasNote(caughtUpOut.Notes, "caught up on library episodes") || !hasNote(caughtUpOut.Notes, "upcoming") {
		t.Errorf("expected caught-up and upcoming note, got notes=%v", caughtUpOut.Notes)
	}
}

// musicGenresClient serves two music libraries and one movie library. The
// music libraries share one genre by Id and one Id-less genre by
// case-insensitive name. Each /Genres request's params are appended to
// genreCalls, and any other endpoint is appended to otherEndpoints.
func musicGenresClient(genreCalls *[]url.Values, otherEndpoints *[]string) *mockClient {
	genresByLibrary := map[string][]map[string]any{
		"lib-music-a": {
			{"Id": "genre-c", "Name": "Genre C", "Type": "MusicGenre"},
			{"Id": "genre-a", "Name": "Genre A", "Type": "MusicGenre"},
			{"Name": "Genre D", "Type": "MusicGenre"},
		},
		"lib-music-videos": {
			{"Id": "genre-a", "Name": "Genre A", "Type": "MusicGenre"},
		},
		"lib-music-b": {
			{"Id": "genre-c", "Name": "Genre C", "Type": "MusicGenre"},
			{"Id": "genre-b", "Name": "Genre B", "Type": "MusicGenre"},
			{"Name": "genre d", "Type": "MusicGenre"},
		},
	}
	return &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/UserViews":
				if got := params.Get("UserId"); got != "test-user-id" {
					return fmt.Errorf("/UserViews UserId = %q", got)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{
					{"Name": "Music A", "Id": "lib-music-a", "CollectionType": "music"},
					{"Name": "Movies", "Id": "lib-movies", "CollectionType": "movies"},
					{"Name": "Music Videos", "Id": "lib-music-videos", "CollectionType": "musicvideos"},
					{"Name": "Music B", "Id": "lib-music-b", "CollectionType": "music"},
				}}, dest)
			case "/Genres":
				*genreCalls = append(*genreCalls, maps.Clone(params))
				items := genresByLibrary[params.Get("ParentId")]
				total := len(items)
				if limit, err := strconv.Atoi(params.Get("Limit")); err == nil && limit < total {
					items = items[:limit]
				}
				return jsonInto(map[string]any{"Items": items, "TotalRecordCount": total}, dest)
			default:
				*otherEndpoints = append(*otherEndpoints, endpoint)
				return nil
			}
		},
	}
}

func TestMusicGenres_MergesMusicLibraries(t *testing.T) {
	var genreCalls []url.Values
	var otherEndpoints []string
	mc := musicGenresClient(&genreCalls, &otherEndpoints)

	result := callTool(t, mc, "", "jellyfin_music", map[string]any{
		"action": "genres",
		"query":  "Genre",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if len(otherEndpoints) != 0 {
		t.Errorf("unexpected endpoints called: %v", otherEndpoints)
	}
	wantLibraries := []string{"lib-music-a", "lib-music-videos", "lib-music-b"}
	if len(genreCalls) != len(wantLibraries) {
		t.Fatalf("got %d /Genres calls, want %d", len(genreCalls), len(wantLibraries))
	}
	for i, want := range wantLibraries {
		p := genreCalls[i]
		if got := p.Get("ParentId"); got != want {
			t.Errorf("call %d ParentId = %q, want %q", i, got, want)
		}
		if got := p.Get("UserId"); got != "test-user-id" {
			t.Errorf("call %d UserId = %q, want test-user-id", i, got)
		}
		if got := p.Get("SearchTerm"); got != "Genre" {
			t.Errorf("call %d SearchTerm = %q, want Genre", i, got)
		}
	}
	if !strings.Contains(text, "Music genres (4)") {
		t.Errorf("expected 4 merged genres, got: %s", text)
	}
	if n := strings.Count(text, "genre-c"); n != 1 {
		t.Errorf("genre shared by Id appears %d times, want 1: %s", n, text)
	}
	if strings.Contains(text, `"genre d"`) {
		t.Errorf("Id-less genre was not de-duplicated by name: %s", text)
	}
	idxA := strings.Index(text, "Genre A")
	idxB := strings.Index(text, "Genre B")
	idxC := strings.Index(text, "Genre C")
	idxD := strings.Index(text, "Genre D")
	if idxA < 0 || idxA > idxB || idxB > idxC || idxC > idxD {
		t.Errorf("genres not sorted by name (A=%d B=%d C=%d D=%d): %s", idxA, idxB, idxC, idxD, text)
	}
}

func TestMusicGenres_LimitAppliesToMergedList(t *testing.T) {
	var genreCalls []url.Values
	var otherEndpoints []string
	mc := musicGenresClient(&genreCalls, &otherEndpoints)

	result := callTool(t, mc, "", "jellyfin_music", map[string]any{
		"action": "genres",
		"limit":  2,
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if !strings.Contains(text, "Music genres (2)") {
		t.Errorf("expected 2 genres, got: %s", text)
	}
	if !strings.Contains(text, "Genre A") || strings.Contains(text, "Genre C") {
		t.Errorf("expected the first two genres by name, got: %s", text)
	}
	for i, p := range genreCalls {
		if p.Has("SearchTerm") {
			t.Errorf("call %d sent SearchTerm without a query", i)
		}
	}
}

func TestMusicGenres_NoMusicLibrary(t *testing.T) {
	var genreCalls int
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/UserViews" {
				return jsonInto(map[string]any{"Items": []map[string]any{
					{"Name": "Movies", "Id": "lib-movies", "CollectionType": "movies"},
					{"Name": "Shows", "Id": "lib-shows", "CollectionType": "tvshows"},
				}}, dest)
			}
			genreCalls++
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_music", map[string]any{
		"action": "genres",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Errorf("expected a non-error result, got error: %s", text)
	}
	if !strings.Contains(text, "No music or music-video library") {
		t.Errorf("expected no-music-library message, got: %s", text)
	}
	if genreCalls != 0 {
		t.Errorf("got %d genre requests, want 0", genreCalls)
	}
}

func TestMusic_ArtistsAlbumArtistsGenresAndInstantMix(t *testing.T) {
	const (
		artistID = "11111111111111111111111111111111"
		genreID  = "22222222222222222222222222222222"
		movieID  = "33333333333333333333333333333333"
		missID   = "44444444444444444444444444444444"
	)

	var artistParams url.Values
	hasMusicView := true
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/UserViews":
				if hasMusicView {
					return jsonInto(map[string]any{"Items": []map[string]any{
						{"Name": "Music", "Id": "lib-music", "CollectionType": "music"},
					}}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{
					{"Name": "Movies", "Id": "lib-movies", "CollectionType": "movies"},
				}}, dest)
			case "/Artists", "/Artists/AlbumArtists":
				artistParams = maps.Clone(params)
				if params.Get("SearchTerm") == "Harbor Typo" {
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				}
				if !hasMusicView {
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id":         artistID,
							"Name":       "Cinder Harbor",
							"Type":       "MusicArtist",
							"Overview":   "Long bio that must not be requested or echoed in list rows.",
							"Genres":     []string{"Indie", "Ambient"},
							"SongCount":  9,
							"AlbumCount": 2,
							"UserData":   map[string]any{"IsFavorite": true},
						},
					},
					"TotalRecordCount": 12,
				}, dest)
			case "/Genres":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": genreID, "Name": "Ambient", "Type": "MusicGenre", "SongCount": 9, "AlbumCount": 2},
					},
					"TotalRecordCount": 4,
				}, dest)
			case "/Items":
				switch params.Get("IncludeItemTypes") {
				case "Audio":
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 15}, dest)
				case "MusicAlbum":
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 5}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
			case "/Items/" + artistID:
				return jsonInto(map[string]any{"Id": artistID, "Name": "Cinder Harbor", "Type": "MusicArtist"}, dest)
			case "/Items/" + genreID:
				return jsonInto(map[string]any{"Id": genreID, "Name": "Ambient", "Type": "MusicGenre"}, dest)
			case "/Items/" + movieID:
				return jsonInto(map[string]any{"Id": movieID, "Name": "Glass Meridian", "Type": "Movie"}, dest)
			case "/Items/" + missID:
				return &jf.APIError{StatusCode: 404, Body: "not found"}
			case "/Items/Cinder%20Harbor":
				return &jf.APIError{StatusCode: 400, Body: "invalid guid"}
			case "/Items/" + artistID + "/InstantMix", "/Items/" + genreID + "/InstantMix":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id":                "track-1",
							"Name":              "Tide Line",
							"Type":              "Audio",
							"Artists":           []string{"Cinder Harbor"},
							"Album":             "Driftwood",
							"RunTimeTicks":      int64(215) * jf.TicksPerSecond, // 3:35
							"IndexNumber":       2,
							"ParentIndexNumber": 1,
						},
						{
							"Id":           "track-2",
							"Name":         "Signal North",
							"Type":         "Audio",
							"Artists":      []string{"Vela Coast"},
							"Album":        "Night Pier",
							"RunTimeTicks": int64(251) * jf.TicksPerSecond, // 4:11
							"IndexNumber":  5,
						},
					},
					"TotalRecordCount": 2,
				}, dest)
			}
			return &jf.APIError{StatusCode: 500, Body: "unexpected endpoint " + endpoint}
		},
	}

	// 1. album_artists requests Genres,ItemCounts (no Overview), outputs genres + counts, and says "album artists".
	aaRes := callTool(t, mc, "", "jellyfin_music", map[string]any{"action": "album_artists", "limit": 1})
	aaTxt := resultText(t, aaRes)
	if aaRes.IsError {
		t.Fatalf("unexpected album_artists error: %s", aaTxt)
	}
	if got := artistParams.Get("Fields"); got != "Genres,ItemCounts" {
		t.Errorf("Fields = %q, want Genres,ItemCounts", got)
	}
	for _, want := range []string{"Found 1 album artists", "of 12 total", `"song_count":9`, `"album_count":2`, `"Ambient"`, `"favorite":true`} {
		if !strings.Contains(aaTxt, want) {
			t.Errorf("album_artists output missing %q: %s", want, aaTxt)
		}
	}
	if strings.Contains(aaTxt, "Long bio") {
		t.Errorf("album_artists leaked overview bio: %s", aaTxt)
	}

	// 2. Zero-match substring query gives near-match/substring guidance and suggests Cinder Harbor.
	zeroRes := callTool(t, mc, "", "jellyfin_music", map[string]any{"action": "artists", "query": "Harbor Typo"})
	zeroTxt := resultText(t, zeroRes)
	if zeroRes.IsError || !strings.Contains(zeroTxt, "substring") || !strings.Contains(zeroTxt, "shorter") || !strings.Contains(zeroTxt, "Cinder Harbor") {
		t.Errorf("expected substring hint and close artist suggestion on zero match, got: %s", zeroTxt)
	}

	// 3. Genres includes song_count/album_count, cut total count, and distinct library totals.
	genRes := callTool(t, mc, "", "jellyfin_music", map[string]any{"action": "genres", "limit": 1})
	genTxt := resultText(t, genRes)
	if genRes.IsError || !strings.Contains(genTxt, `"song_count":9`) || !strings.Contains(genTxt, "of 4 total") || !strings.Contains(genTxt, "15 distinct songs and 5 distinct albums") {
		t.Errorf("expected genre counts, cut total, and distinct library totals, got: %s", genTxt)
	}

	// 4. Non-music Movie seed is rejected with isError naming item and type.
	movMix := callTool(t, mc, "", "jellyfin_music", map[string]any{"action": "instant_mix", "item_id": movieID})
	movTxt := resultText(t, movMix)
	if !movMix.IsError || !strings.Contains(movTxt, "Glass Meridian") || !strings.Contains(movTxt, "Movie") || !strings.Contains(movTxt, "MusicGenre") {
		t.Errorf("expected Movie seed rejection naming MusicGenre, got: %s", movTxt)
	}

	// 5. Name passed as item_id and missing 32-hex ID return actionable ID hints.
	nameMix := callTool(t, mc, "", "jellyfin_music", map[string]any{"action": "instant_mix", "item_id": "Cinder Harbor"})
	if !nameMix.IsError || !strings.Contains(resultText(t, nameMix), "32-character Jellyfin ID") {
		t.Errorf("expected name-as-ID error hint, got: %s", resultText(t, nameMix))
	}
	missMix := callTool(t, mc, "", "jellyfin_music", map[string]any{"action": "instant_mix", "item_id": missID})
	if !missMix.IsError || !strings.Contains(resultText(t, missMix), "was not found") {
		t.Errorf("expected 404 not-found error hint, got: %s", resultText(t, missMix))
	}

	// 6. Genre-seeded instant_mix succeeds, reports seed name + exact summed duration (7:46) + distinct artists + cap note, and omits track numbers.
	mixRes := callTool(t, mc, "", "jellyfin_music", map[string]any{"action": "instant_mix", "item_id": genreID, "limit": 2})
	mixTxt := resultText(t, mixRes)
	if mixRes.IsError {
		t.Fatalf("unexpected genre instant_mix error: %s", mixTxt)
	}
	for _, want := range []string{`from MusicGenre 'Ambient'`, "2 tracks", "exact total duration 7:46", "2 artists: Cinder Harbor, Vela Coast", "stopped at limit=2"} {
		if !strings.Contains(mixTxt, want) {
			t.Errorf("instant_mix output missing %q: %s", want, mixTxt)
		}
	}
	if strings.Contains(mixTxt, "index_number") || strings.Contains(mixTxt, "parent_index_number") {
		t.Errorf("instant_mix output kept album track numbers: %s", mixTxt)
	}

	// 7. Stray parameters and invalid actions fail before querying.
	for _, badArgs := range []map[string]any{
		{"action": "instant_mix", "query": "Cinder Harbor"},
		{"action": "artists", "item_id": artistID},
		{"action": "unknown_action"},
	} {
		badRes := callTool(t, mc, "", "jellyfin_music", badArgs)
		if !badRes.IsError {
			t.Errorf("expected error for %v, got: %s", badArgs, resultText(t, badRes))
		}
	}

	// 8. Empty artists when server has only non-music libraries notes missing music library and present libraries.
	hasMusicView = false
	noLibRes := callTool(t, mc, "", "jellyfin_music", map[string]any{"action": "artists"})
	if noLibRes.IsError || !strings.Contains(resultText(t, noLibRes), "no music or music-video library is configured") {
		t.Errorf("expected missing music library note, got: %s", resultText(t, noLibRes))
	}
}

func TestMusic_FiltersPagingCountSortUserScopeAndDeprecatedArtistsContract(t *testing.T) {
	var lastArtistParams, lastGenreParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "u-viewer", "Name": "viewer"},
				}, dest)
			case "/UserViews":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "lib-music-1", "Name": "Music", "CollectionType": "music"},
						{"Id": "lib-movies-1", "Name": "Movies", "CollectionType": "movies"},
					},
				}, dest)
			case "/Artists", "/Artists/AlbumArtists":
				lastArtistParams = maps.Clone(params)
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "ar-1", "Name": "Lowlight Arcade", "Type": "MusicArtist", "Genres": []string{"Rock"}, "SongCount": 4, "AlbumCount": 1, "UserData": map[string]any{"IsFavorite": true}},
						{"Id": "ar-2", "Name": "Cinder Harbor", "Type": "MusicArtist", "Genres": []string{"Rock"}, "SongCount": 14, "AlbumCount": 3, "UserData": map[string]any{"IsFavorite": true}},
						{"Id": "ar-3", "Name": "Ada Verano", "Type": "MusicArtist", "Genres": []string{"Rock"}, "SongCount": 8, "AlbumCount": 2, "UserData": map[string]any{"IsFavorite": true}},
					},
					"TotalRecordCount": 3,
				}, dest)
			case "/Genres":
				lastGenreParams = maps.Clone(params)
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "g-1", "Name": "Ambient", "Type": "MusicGenre", "SongCount": 5, "AlbumCount": 1, "UserData": map[string]any{"IsFavorite": true}},
						{"Id": "g-2", "Name": "Rock", "Type": "MusicGenre", "SongCount": 12, "AlbumCount": 4, "UserData": map[string]any{"IsFavorite": true}},
					},
					"TotalRecordCount": 2,
				}, dest)
			case "/Items":
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 17}, dest)
			default:
				return &jf.APIError{StatusCode: 404, Body: "not found"}
			}
		},
	}

	// Filters + SongCount sort + start_index + user_id + parent_id on artists.
	res := callTool(t, mc, "find-media", "jellyfin_music", map[string]any{
		"action":      "artists",
		"user_id":     "viewer",
		"parent_id":   "Music",
		"genre":       "Rock, Shoegaze",
		"is_favorite": true,
		"sort_by":     "SongCount",
		"sort_order":  "Descending",
		"start_index": 1,
		"limit":       1,
	})
	if res.IsError {
		t.Fatalf("unexpected artists error: %s", resultText(t, res))
	}
	if lastArtistParams.Get("UserId") != "u-viewer" || lastArtistParams.Get("ParentId") != "lib-music-1" || lastArtistParams.Get("Genres") != "Rock|Shoegaze" || lastArtistParams.Get("IsFavorite") != "true" {
		t.Errorf("unexpected /Artists params: %v", lastArtistParams)
	}
	out := structured[jf.MusicOutput](t, res)
	if out.User != "viewer" || out.Library != "Music" || out.Artists == nil || len(*out.Artists) != 1 || (*out.Artists)[0].Name != "Ada Verano" || out.NextStartIndex == nil || *out.NextStartIndex != 2 {
		t.Errorf("unexpected sorted/paged MusicOutput: %+v", out)
	}

	// Filters on genres (parent_id, is_favorite, sort_by=SongCount).
	gRes := callTool(t, mc, "find-media", "jellyfin_music", map[string]any{
		"action":      "genres",
		"user_id":     "viewer",
		"parent_id":   "Music",
		"is_favorite": true,
		"sort_by":     "SongCount",
		"limit":       1,
	})
	if gRes.IsError {
		t.Fatalf("unexpected genres error: %s", resultText(t, gRes))
	}
	if lastGenreParams.Get("ParentId") != "lib-music-1" || lastGenreParams.Get("IsFavorite") != "true" {
		t.Errorf("unexpected /Genres params: %v", lastGenreParams)
	}
	gOut := structured[jf.MusicOutput](t, gRes)
	if gOut.Genres == nil || len(*gOut.Genres) != 1 || (*gOut.Genres)[0].Name != "Rock" {
		t.Errorf("expected top SongCount genre Rock, got: %+v", gOut)
	}

	// Missing music library name on parent_id lists present libraries clearly.
	missLib := callTool(t, mc, "find-media", "jellyfin_music", map[string]any{
		"action":    "genres",
		"parent_id": "Kids Music",
	})
	if !missLib.IsError || !strings.Contains(resultText(t, missLib), "Movies") {
		t.Errorf("expected missing library error naming present libraries, got: %s", resultText(t, missLib))
	}
}

func TestPeople_Persons_SingleRequest(t *testing.T) {
	var calls []url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint != "/Persons" {
				return nil
			}
			calls = append(calls, maps.Clone(params))
			// Mirrors Jellyfin 10.11: StartIndex is ignored and the total is
			// the number of items returned.
			n, _ := strconv.Atoi(params.Get("Limit"))
			n = min(n, 250)
			items := make([]map[string]any, n)
			for i := range items {
				items[i] = map[string]any{"Id": fmt.Sprintf("person-%d", i), "Name": fmt.Sprintf("Person %d", i), "Type": "Person"}
			}
			return jsonInto(map[string]any{"Items": items, "TotalRecordCount": n}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_search", map[string]any{
		"type":  "Person",
		"query": "Person",
		"limit": 500,
	})

	out := structured[jf.ItemListOutput](t, result)
	if len(calls) != 1 {
		t.Fatalf("got %d /Persons requests, want 1", len(calls))
	}
	p := calls[0]
	if got := p.Get("Limit"); got != "500" {
		t.Errorf("Limit = %q, want 500", got)
	}
	if p.Has("StartIndex") {
		t.Errorf("StartIndex sent (%q); /Persons cannot be paged on Jellyfin 10.11", p.Get("StartIndex"))
	}
	if got := p.Get("UserId"); got != "test-user-id" {
		t.Errorf("UserId = %q, want test-user-id", got)
	}
	if got := p.Get("searchTerm"); got != "Person" {
		t.Errorf("searchTerm = %q, want Person", got)
	}
	// Jellyfin 12 lists music credits among persons; the artists actions
	// list them on every version.
	if got := p.Get("ExcludePersonTypes"); got != "Artist,AlbumArtist" {
		t.Errorf("ExcludePersonTypes = %q, want Artist,AlbumArtist", got)
	}
	if out.Shown != 250 || len(out.Items) != 250 {
		t.Errorf("expected 250 persons, got shown=%d len=%d", out.Shown, len(out.Items))
	}
}

func TestPeople_Persons_ReportsTotal(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint != "/Persons" {
				return nil
			}
			return jsonInto(map[string]any{
				"Items": []map[string]any{
					{"Id": "person-1", "Name": "Person A", "Type": "Person"},
					{"Id": "person-2", "Name": "Person B", "Type": "Person"},
				},
				"TotalRecordCount": 40,
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_search", map[string]any{
		"type":  "Person",
		"limit": 2,
	})

	out := structured[jf.ItemListOutput](t, result)
	if out.Shown != 2 || out.TotalCount != 40 || !hasNote(out.Notes, "More results match than are shown") {
		t.Errorf("expected shown=2 total=40 with more-results note, got: %+v", out)
	}
}

func TestMetadata_Update_GetsItemByItemsRoute(t *testing.T) {
	var gotEndpoint, postEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gotEndpoint = endpoint
			gotParams = maps.Clone(params)
			return jsonInto(map[string]any{"Id": "item-1", "Name": "Test Movie"}, dest)
		},
		postNoContentFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
			postEndpoint = endpoint
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":  "update",
		"item_id": "item-1",
		"confirm": true,
		"name":    "Test Movie Renamed",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if gotEndpoint != "/Items/item-1" {
		t.Errorf("GET endpoint = %q, want /Items/item-1", gotEndpoint)
	}
	if got := gotParams.Get("UserId"); got != "test-user-id" {
		t.Errorf("UserId = %q, want test-user-id", got)
	}
	if postEndpoint != "/Items/item-1" {
		t.Errorf("POST endpoint = %q, want /Items/item-1", postEndpoint)
	}
}

func TestMetadata_BatchUpdate_GetsItemsByItemsRoute(t *testing.T) {
	type call struct {
		endpoint string
		params   url.Values
	}
	var calls []call
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			calls = append(calls, call{endpoint, maps.Clone(params)})
			return jsonInto(map[string]any{"Name": "Test Movie"}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":   "batch_update",
		"item_ids": []string{"item-1", "item-2"},
		"name":     "Test Movie Renamed",
		"dry_run":  false,
		"confirm":  true,
	})

	text := resultText(t, result)
	if !strings.Contains(text, "Updated 2 of 2") {
		t.Errorf("expected both items updated, got: %s", text)
	}
	want := []string{"/Items/item-1", "/Items/item-2"}
	if len(calls) != len(want) {
		t.Fatalf("got %d GET calls, want %d", len(calls), len(want))
	}
	for i, c := range calls {
		if c.endpoint != want[i] {
			t.Errorf("call %d endpoint = %q, want %q", i, c.endpoint, want[i])
		}
		if got := c.params.Get("UserId"); got != "test-user-id" {
			t.Errorf("call %d UserId = %q, want test-user-id", i, got)
		}
	}
}
