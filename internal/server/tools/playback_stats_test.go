package tools_test

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"testing"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func TestPlaybackStats_InvalidActionAndTypeValidation(t *testing.T) {
	calls := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			calls++
			return nil
		},
	}

	badAct := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{"action": "bogus"})
	if !badAct.IsError {
		t.Fatalf("expected error for invalid action, got %s", resultText(t, badAct))
	}

	missingItem := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{"action": "played_status"})
	if !missingItem.IsError || !strings.Contains(resultText(t, missingItem), "item_id is required") {
		t.Errorf("expected item_id required error, got: %s", resultText(t, missingItem))
	}

	for _, action := range []string{"played_status", "most_played", "unwatched_by_all"} {
		for _, badType := range []string{"BoxSet", "Folder", "MusicAlbum", "Movie,Series", "Podcast"} {
			args := map[string]any{"action": action, "type": badType}
			if action == "played_status" {
				args["item_id"] = "Sample Film"
			}
			res := callTool(t, mc, "", "jellyfin_playback_stats", args)
			if !res.IsError || (!strings.Contains(resultText(t, res), "must be one of") && !strings.Contains(resultText(t, res), "does not equal any of")) {
				t.Errorf("%s type=%q: expected validation error, got isError=%v: %s", action, badType, res.IsError, resultText(t, res))
			}
		}
	}

	// Household-wide actions reject user_id with zero network calls rather than silently ignoring it.
	for _, action := range []string{"played_status", "most_played", "unwatched_by_all"} {
		args := map[string]any{"action": action, "user_id": "UserA"}
		if action == "played_status" {
			args["item_id"] = "Sample Film"
		}
		res := callTool(t, mc, "", "jellyfin_playback_stats", args)
		if !res.IsError || !strings.Contains(resultText(t, res), "user_id is not supported") {
			t.Errorf("%s user_id=UserA: expected rejection error, got isError=%v: %s", action, res.IsError, resultText(t, res))
		}
	}
	// Unsupported per-action parameters fail closed with zero network calls (playback_history now supports item_id).
	for _, action := range []string{"most_played", "unwatched_by_all"} {
		res := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{"action": action, "item_id": "Sample Film"})
		if !res.IsError || !strings.Contains(resultText(t, res), "item_id is not supported") {
			t.Errorf("%s item_id: expected rejection error, got isError=%v: %s", action, res.IsError, resultText(t, res))
		}
	}
	for _, action := range []string{"played_status", "most_played", "unwatched_by_all"} {
		args := map[string]any{"action": action, "verified_only": false}
		if action == "played_status" {
			args["item_id"] = "Sample Film"
		}
		res := callTool(t, mc, "", "jellyfin_playback_stats", args)
		if !res.IsError || !strings.Contains(resultText(t, res), "verified_only is only supported") {
			t.Errorf("%s verified_only: expected rejection error, got isError=%v: %s", action, res.IsError, resultText(t, res))
		}
	}
	seriesHist := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{"action": "playback_history", "type": "Series"})
	if !seriesHist.IsError || !strings.Contains(resultText(t, seriesHist), "type=Episode") {
		t.Errorf("playback_history type=Series: expected Episode hint, got: %s", resultText(t, seriesHist))
	}
	if calls != 0 {
		t.Errorf("made %d network calls on invalid inputs, want 0", calls)
	}
}

func TestPlaybackStats_PlaybackHistory_FilteringAndTruncationNotes(t *testing.T) {
	const userAID = "88112233445566778899aabbccddeeff"
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": userAID, "Name": "UserA"},
				}, dest)
			case "/Items":
				if params.Get("UserId") != userAID {
					t.Errorf("UserId = %q, want %q", params.Get("UserId"), userAID)
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id": "m-verified", "Name": "Test Movie A", "Type": "Movie",
							"UserData": map[string]any{"Played": true, "PlayCount": 3, "LastPlayedDate": "2026-04-01T12:00:00Z"},
						},
						{
							"Id": "m-manual", "Name": "Sample Film", "Type": "Movie",
							"UserData": map[string]any{"Played": true, "PlayCount": 1, "LastPlayedDate": "2026-03-20T12:00:00Z"},
						},
					},
					"TotalRecordCount": 10,
				}, dest)
			case "/System/ActivityLog/Entries":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Type": "VideoPlaybackStopped", "UserId": userAID, "ItemId": "m-verified"},
					},
					"TotalRecordCount": 1,
				}, dest)
			}
			return nil
		},
	}

	// Default verified_only=true keeps only verified playback and explains partial window check.
	verOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "playback_history",
		"user_id": "UserA",
		"limit":   2,
	}))
	if verOut.History == nil || len(*verOut.History) != 1 {
		t.Fatalf("verified history = %+v, want 1 entry", verOut.History)
	}
	if (*verOut.History)[0].ID != "m-verified" || (*verOut.History)[0].PlayCount != 3 || (*verOut.History)[0].ActualPlayback == nil || !*(*verOut.History)[0].ActualPlayback {
		t.Errorf("verified entry = %+v", (*verOut.History)[0])
	}
	if verOut.TotalCount == nil || *verOut.TotalCount != 10 || verOut.Shown == nil || *verOut.Shown != 1 {
		t.Errorf("counts: total=%v shown=%v, want 10 and 1", verOut.TotalCount, verOut.Shown)
	}
	if !hasNote(verOut.Notes, "Checked the 2 most recently played items out of 10 marked played") {
		t.Errorf("expected truncation check note, got: %v", verOut.Notes)
	}

	// verified_only=false includes both verified and manually marked items.
	allOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":        "playback_history",
		"user_id":       "UserA",
		"verified_only": false,
		"limit":         2,
	}))
	if allOut.History == nil || len(*allOut.History) != 2 {
		t.Fatalf("unverified history = %+v, want 2 entries", allOut.History)
	}
	if (*allOut.History)[1].ID != "m-manual" || (*allOut.History)[1].ActualPlayback == nil || *(*allOut.History)[1].ActualPlayback {
		t.Errorf("manual entry = %+v, want actual_playback=false", (*allOut.History)[1])
	}
	if !hasNote(allOut.Notes, "Showing 2 of 10") {
		t.Errorf("expected Showing 2 of 10 note, got: %v", allOut.Notes)
	}

	// Single-page verified_only=true (total == len(rawItems)) also explains excluded unverified items.
	singlePageMC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": userAID, "Name": "UserA"}}, dest)
			case "/Items":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "m-verified", "Name": "Test Movie A", "Type": "Movie", "UserData": map[string]any{"Played": true}},
						{"Id": "m-manual", "Name": "Sample Film", "Type": "Movie", "UserData": map[string]any{"Played": true}},
					},
					"TotalRecordCount": 2,
				}, dest)
			case "/System/ActivityLog/Entries":
				return jsonInto(map[string]any{
					"Items":            []map[string]any{{"Type": "VideoPlaybackStopped", "UserId": userAID, "ItemId": "m-verified"}},
					"TotalRecordCount": 1,
				}, dest)
			}
			return nil
		},
	}
	singleOut := structured[jf.PlaybackStatsOutput](t, callTool(t, singlePageMC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "playback_history",
		"user_id": "UserA",
	}))
	if singleOut.TotalCount == nil || *singleOut.TotalCount != 2 || singleOut.Shown == nil || *singleOut.Shown != 1 {
		t.Errorf("single-page counts: total=%v shown=%v, want 2 and 1", singleOut.TotalCount, singleOut.Shown)
	}
	if !hasNote(singleOut.Notes, "Excluded 1 marked-played item with no activity-log playback event") {
		t.Errorf("expected single-page exclusion note, got: %v", singleOut.Notes)
	}
}

func TestPlaybackStats_PlayedStatus_TitleResolutionAnd403Fallback(t *testing.T) {
	const (
		film1984ID = "10000000000000000000000000001984"
		film2021ID = "10000000000000000000000000002021"
	)

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "u-active", "Name": "UserA"},
					{"Id": "u-disabled", "Name": "OldAccount", "Policy": map[string]any{"IsDisabled": true}},
				}, dest)
			case "/Items/" + film2021ID:
				return jsonInto(map[string]any{
					"Id": film2021ID, "Name": "Sample Film", "Type": "Movie", "ProductionYear": 2021,
					"UserData": map[string]any{"Played": params.Get("UserId") == "u-active", "PlayCount": 2, "LastPlayedDate": "2026-02-15T18:00:00Z"},
				}, dest)
			case "/Items":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "folder-sample", "Name": "Sample Film (2021)", "Type": "Folder"},
						{"Id": film1984ID, "Name": "Sample Film", "Type": "Movie", "ProductionYear": 1984},
						{"Id": film2021ID, "Name": "Sample Film", "Type": "Movie", "ProductionYear": 2021},
					},
					"TotalRecordCount": 3,
				}, dest)
			default:
				return &jf.APIError{StatusCode: 400, Body: "invalid GUID"}
			}
		},
	}

	// Ambiguous title without year lists disambiguating years and IDs.
	ambig := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "Sample Film",
	})
	if !ambig.IsError || !strings.Contains(resultText(t, ambig), "1984") || !strings.Contains(resultText(t, ambig), "2021") {
		t.Errorf("expected year disambiguation error for 'Sample Film', got: %s", resultText(t, ambig))
	}

	// Title with year resolves cleanly, ignores Folder item, and skips disabled user.
	out := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "Sample Film (2021)",
	}))
	if out.ItemSummary == nil || out.ItemSummary.ID != film2021ID || out.ItemSummary.Name != "Sample Film" {
		t.Fatalf("item_summary = %+v, want Sample Film (%s)", out.ItemSummary, film2021ID)
	}
	if out.Users == nil || len(*out.Users) != 1 || (*out.Users)[0].Name != "UserA" || !(*out.Users)[0].Played || (*out.Users)[0].PlayCount != 2 {
		t.Errorf("users = %+v, want only enabled user UserA played=true play_count=2", out.Users)
	}

	// Non-admin 403 on /Users falls back to current user (resolving their Name via /Users/{id}) with an explanatory note.
	mc403 := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return &jf.APIError{StatusCode: 403, Body: "Forbidden"}
			case "/Users/test-user-id":
				return jsonInto(map[string]any{"Id": "test-user-id", "Name": "UserA"}, dest)
			case "/Items/" + film2021ID:
				return jsonInto(map[string]any{
					"Id": film2021ID, "Name": "Sample Film", "Type": "Movie",
					"UserData": map[string]any{"Played": true, "PlayCount": 1},
				}, dest)
			}
			return nil
		},
	}
	fbOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc403, "", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": film2021ID,
	}))
	if fbOut.Users == nil || len(*fbOut.Users) != 1 || !(*fbOut.Users)[0].Played || (*fbOut.Users)[0].Name != "UserA" {
		t.Errorf("403 fallback users = %+v, want UserA played=true", fbOut.Users)
	}
	if !hasNote(fbOut.Notes, "403 Forbidden") {
		t.Errorf("expected 403 fallback note, got: %v", fbOut.Notes)
	}
}

func TestPlaybackStats_MostPlayed_MoviesAndSeriesHouseholdAggregation(t *testing.T) {
	const moviesLibID = "11111111111111111111111111111111"
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Library/VirtualFolders":
				return jsonInto([]map[string]any{
					{"Name": "Movies", "ItemId": moviesLibID, "CollectionType": "movies"},
				}, dest)
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "u-user-a", "Name": "UserA"},
					{"Id": "u-user-b", "Name": "UserB"},
					{"Id": "u-disabled", "Name": "DisabledUser", "Policy": map[string]any{"IsDisabled": true}},
				}, dest)
			case "/Items":
				uid := params.Get("UserId")
				typ := params.Get("IncludeItemTypes")
				if uid == "u-disabled" {
					t.Errorf("unexpected /Items query for disabled user")
				}
				switch {
				case typ == "Movie" && uid == "u-user-a":
					if params.Get("ParentId") != moviesLibID {
						t.Errorf("ParentId = %q, want %q", params.Get("ParentId"), moviesLibID)
					}
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "m-movie-a", "Name": "Test Movie A", "Type": "Movie", "ProductionYear": 2016, "UserData": map[string]any{"Played": true, "PlayCount": 2, "LastPlayedDate": "2026-03-01T10:00:00Z"}},
							{"Id": "m-movie-b", "Name": "Test Movie B", "Type": "Movie", "ProductionYear": 2017, "UserData": map[string]any{"Played": true, "PlayCount": 5, "LastPlayedDate": "2026-04-01T10:00:00Z"}},
						},
						"TotalRecordCount": 2,
					}, dest)
				case typ == "Movie" && uid == "u-user-b":
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "m-movie-a", "Name": "Test Movie A", "Type": "Movie", "ProductionYear": 2016, "UserData": map[string]any{"Played": true, "PlayCount": 1, "LastPlayedDate": "2026-04-10T10:00:00Z"}},
						},
						"TotalRecordCount": 1,
					}, dest)
				case typ == "Episode" && uid == "u-user-a":
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "ep-1", "SeriesId": "s-alpha", "SeriesName": "Series Alpha", "Type": "Episode", "UserData": map[string]any{"Played": true, "PlayCount": 2, "LastPlayedDate": "2026-04-02T10:00:00Z"}},
							{"Id": "ep-2", "SeriesId": "s-alpha", "SeriesName": "Series Alpha", "Type": "Episode", "UserData": map[string]any{"Played": true, "PlayCount": 1, "LastPlayedDate": "2026-04-03T10:00:00Z"}},
							{"Id": "ep-3", "SeriesId": "s-beta", "SeriesName": "Series Beta", "Type": "Episode", "UserData": map[string]any{"Played": true, "PlayCount": 1, "LastPlayedDate": "2026-04-05T10:00:00Z"}},
						},
						"TotalRecordCount": 3,
					}, dest)
				case typ == "Episode" && uid == "u-user-b":
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "ep-3", "SeriesId": "s-beta", "SeriesName": "Series Beta", "Type": "Episode", "UserData": map[string]any{"Played": true, "PlayCount": 1, "LastPlayedDate": "2026-04-06T10:00:00Z"}},
						},
						"TotalRecordCount": 1,
					}, dest)
				}
			}
			return nil
		},
	}

	// Movies: Test Movie A watched by 2 users (total 3 plays) ranks ahead of Test Movie B watched by 1 user (5 plays).
	movieOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action":    "most_played",
		"parent_id": "Movies",
		"limit":     1,
	}))
	if movieOut.TotalCount == nil || *movieOut.TotalCount != 2 || movieOut.Shown == nil || *movieOut.Shown != 1 {
		t.Fatalf("movie most_played counts: total=%v shown=%v, want 2 and 1", movieOut.TotalCount, movieOut.Shown)
	}
	topMovie := (*movieOut.MostPlayed)[0]
	if topMovie.ID != "m-movie-a" || topMovie.UsersPlayed != 2 || topMovie.TotalPlays != 3 || topMovie.LastPlayed != "2026-04-10" {
		t.Errorf("topMovie = %+v, want Test Movie A users_played=2 total_plays=3 last_played=2026-04-10", topMovie)
	}
	if !hasNote(movieOut.Notes, "Showing 1 of 2") {
		t.Errorf("expected truncation note, got: %v", movieOut.Notes)
	}

	// Series: Series Beta watched by 2 users (2 plays) ranks ahead of Series Alpha watched by 1 user across 2 episodes (3 plays).
	seriesOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action": "most_played",
		"type":   "Series",
	}))
	if seriesOut.MostPlayed == nil || len(*seriesOut.MostPlayed) != 2 {
		t.Fatalf("series most_played = %+v, want 2 series", seriesOut.MostPlayed)
	}
	first, second := (*seriesOut.MostPlayed)[0], (*seriesOut.MostPlayed)[1]
	if first.ID != "s-beta" || first.UsersPlayed != 2 || first.TotalPlays != 2 {
		t.Errorf("first series = %+v, want Series Beta users_played=2 total_plays=2", first)
	}
	if second.ID != "s-alpha" || second.UsersPlayed != 1 || second.TotalPlays != 3 {
		t.Errorf("second series = %+v, want Series Alpha users_played=1 total_plays=3", second)
	}
	if !hasNote(seriesOut.Notes, "For Series, users_played counts enabled users") {
		t.Errorf("expected Series aggregation note, got: %v", seriesOut.Notes)
	}
}

func TestPlaybackStats_UnwatchedByAll_MoviesAndSeries(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "u-user-a", "Name": "UserA"},
					{"Id": "u-user-b", "Name": "UserB"},
					{"Id": "u-disabled", "Name": "DisabledUser", "Policy": map[string]any{"IsDisabled": true}},
				}, dest)
			case "/Items":
				uid := params.Get("UserId")
				typ := params.Get("IncludeItemTypes")
				isPlayed := params.Get("IsPlayed") == "true"

				switch {
				case isPlayed && typ == "Movie" && uid == "u-user-a":
					return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "m-watched-a"}}, "TotalRecordCount": 1}, dest)
				case isPlayed && typ == "Movie" && uid == "u-user-b":
					return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "m-watched-b"}}, "TotalRecordCount": 1}, dest)
				case !isPlayed && typ == "Movie":
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "m-watched-a", "Name": "Watched By UserA", "Type": "Movie"},
							{"Id": "m-unwatched-1", "Name": "Unwatched Gem", "Type": "Movie", "DateCreated": "2026-04-01T00:00:00Z"},
							{"Id": "m-watched-b", "Name": "Watched By UserB", "Type": "Movie"},
							{"Id": "m-unwatched-2", "Name": "Only Disabled Watched", "Type": "Movie", "DateCreated": "2026-03-01T00:00:00Z"},
						},
						"TotalRecordCount": 4,
					}, dest)
				case isPlayed && typ == "Episode" && uid == "u-user-b":
					// UserB watched 1 episode of s-partial, so s-partial is NOT unwatched_by_all.
					return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "ep-1", "SeriesId": "s-partial"}}, "TotalRecordCount": 1}, dest)
				case isPlayed && typ == "Series" && uid == "u-user-a":
					// UserA manually marked s-marked played.
					return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "s-marked"}}, "TotalRecordCount": 1}, dest)
				case isPlayed:
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				case !isPlayed && typ == "Series":
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "s-partial", "Name": "Partial Show", "Type": "Series"},
							{"Id": "s-marked", "Name": "Marked Show", "Type": "Series"},
							{"Id": "s-untouched", "Name": "Untouched Show", "Type": "Series"},
						},
						"TotalRecordCount": 3,
					}, dest)
				}
			}
			return nil
		},
	}

	movieOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action": "unwatched_by_all",
		"limit":  1,
	}))
	if movieOut.TotalCount == nil || *movieOut.TotalCount != 2 || movieOut.Shown == nil || *movieOut.Shown != 1 {
		t.Fatalf("movie unwatched_by_all counts: total=%v shown=%v, want 2 and 1", movieOut.TotalCount, movieOut.Shown)
	}
	if (*movieOut.Unwatched)[0].ID != "m-unwatched-1" || (*movieOut.Unwatched)[0].DateAdded != "2026-04-01" {
		t.Errorf("unwatched[0] = %+v, want m-unwatched-1 date_added=2026-04-01", (*movieOut.Unwatched)[0])
	}

	// Full movie list contains both unwatched items and neither watched item.
	movieAll := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action": "unwatched_by_all",
	}))
	var gotMovieIDs []string
	for _, it := range *movieAll.Unwatched {
		gotMovieIDs = append(gotMovieIDs, it.ID)
	}
	if want := []string{"m-unwatched-1", "m-unwatched-2"}; !slices.Equal(gotMovieIDs, want) {
		t.Errorf("unwatched movie IDs = %v, want %v", gotMovieIDs, want)
	}

	// Series excludes both s-partial (episode played by UserB) and s-marked (series marked played by UserA).
	seriesOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action": "unwatched_by_all",
		"type":   "Series",
	}))
	if seriesOut.Unwatched == nil || len(*seriesOut.Unwatched) != 1 || (*seriesOut.Unwatched)[0].ID != "s-untouched" {
		t.Errorf("series unwatched = %+v, want only s-untouched", seriesOut.Unwatched)
	}
}

func TestPlaybackStats_PlayedStatus_SeriesEpisodesBoundsAndSameYearTypeFilter(t *testing.T) {
	const (
		movieID  = "10000000000000000000000000002015"
		seriesID = "20000000000000000000000000002015"
	)

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "u-null", "Name": "NullUnplayed"},
					{"Id": "u-over", "Name": "OverCount"},
					{"Id": "u-done", "Name": "MarkedPlayedNoCount"},
				}, dest)
			case "/Items/" + seriesID:
				var ud map[string]any
				switch params.Get("UserId") {
				case "u-null":
					// Omitted UnplayedItemCount with Played=false must NOT report 10 of 10 played.
					ud = map[string]any{"Played": false}
				case "u-over":
					// Cached UnplayedItemCount > non-missing totalEpisodes must clamp at 0, not negative.
					ud = map[string]any{"Played": false, "UnplayedItemCount": 12}
				case "u-done":
					ud = map[string]any{"Played": true}
				default:
					ud = map[string]any{"Played": false, "UnplayedItemCount": 10}
				}
				return jsonInto(map[string]any{
					"Id": seriesID, "Name": "Shared Title", "Type": "Series", "ProductionYear": 2015,
					"UserData": ud,
				}, dest)
			case "/Items/" + movieID:
				return jsonInto(map[string]any{
					"Id": movieID, "Name": "Shared Title", "Type": "Movie", "ProductionYear": 2015,
				}, dest)
			case "/Items":
				if params.Get("ParentId") == seriesID {
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 10}, dest)
				}
				items := []map[string]any{
					{"Id": movieID, "Name": "Shared Title", "Type": "Movie", "ProductionYear": 2015},
					{"Id": seriesID, "Name": "Shared Title", "Type": "Series", "ProductionYear": 2015},
				}
				if want := params.Get("IncludeItemTypes"); want != "" {
					var filtered []map[string]any
					for _, it := range items {
						if strings.EqualFold(jf.GetString(it, "Type"), want) {
							filtered = append(filtered, it)
						}
					}
					items = filtered
				}
				return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
			default:
				return &jf.APIError{StatusCode: 400, Body: "invalid GUID"}
			}
		},
	}

	// Without type, same-year Movie + Series reports both types clearly in disambiguation error.
	ambig := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "Shared Title (2015)",
	})
	if !ambig.IsError || !strings.Contains(resultText(t, ambig), "Movie, 2015") || !strings.Contains(resultText(t, ambig), "Series, 2015") {
		t.Errorf("expected Movie/Series disambiguation, got: %s", resultText(t, ambig))
	}

	// Passing type=Series resolves cleanly and handles nil/over-counted UnplayedItemCount safely.
	out := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "Shared Title (2015)",
		"type":    "Series",
	}))
	if out.ItemSummary == nil || out.ItemSummary.ID != seriesID || out.ItemSummary.TotalEpisodes != 10 {
		t.Fatalf("item_summary = %+v", out.ItemSummary)
	}
	users := *out.Users
	if len(users) != 3 {
		t.Fatalf("len(users) = %d, want 3", len(users))
	}
	if users[0].Played || users[0].EpisodesPlayed != nil {
		t.Errorf("NullUnplayed = %+v, want played=false and episodes_played=nil", users[0])
	}
	if users[1].Played || users[1].EpisodesPlayed == nil || *users[1].EpisodesPlayed != 0 {
		t.Errorf("OverCount = %+v, want episodes_played=0 (clamped >= 0)", users[1])
	}
	if !users[2].Played || users[2].EpisodesPlayed == nil || *users[2].EpisodesPlayed != 10 {
		t.Errorf("MarkedPlayedNoCount = %+v, want played=true and episodes_played=10", users[2])
	}

	// Explicit Movie GUID with type=Series returns a clear type-mismatch error.
	mismatch := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": movieID,
		"type":    "Series",
	})
	if !mismatch.IsError || !strings.Contains(resultText(t, mismatch), "does not match type=Series") {
		t.Errorf("expected type mismatch error, got: %s", resultText(t, mismatch))
	}
}

func TestPlaybackStats_ResumeProgressDeviceMarkedOnlyInProgressAndNotes(t *testing.T) {
	const (
		userAID    = "88112233445566778899aabbccddeeff"
		soleFilmID = "10000000000000000000000000002024"
		seriesID   = "20000000000000000000000000002024"
	)

	// 1. played_status rejects limit, resolves sole partial match with note + year + resume progress + datetime,
	//    notes failed Series episode count, marks only 403/404 as unread, and omits absent tools on monitor-media.
	badLimit := callTool(t, &mockClient{}, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "Harbor",
		"limit":   10,
	})
	if !badLimit.IsError || !strings.Contains(resultText(t, badLimit), "limit is not supported") {
		t.Errorf("expected limit rejection on played_status, got: %s", resultText(t, badLimit))
	}

	monErr := callTool(t, &mockClient{}, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "Harbor",
		"user_id": "UserA",
	})
	if !monErr.IsError || strings.Contains(resultText(t, monErr), "jellyfin_user_data") {
		t.Errorf("monitor-media error must not reference absent jellyfin_user_data: %s", resultText(t, monErr))
	}

	statusMC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				if params.Get("isDisabled") != "false" {
					t.Errorf("/Users isDisabled = %q, want false", params.Get("isDisabled"))
				}
				return jsonInto([]map[string]any{
					{"Id": "test-user-id", "Name": "CallerUser"},
					{"Id": "u-hidden", "Name": "RestrictedUser"},
				}, dest)
			case "/Items/Harbor":
				return &jf.APIError{StatusCode: 400, Body: "invalid GUID"}
			case "/Items":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": soleFilmID, "Name": "Harbor: Part Two", "Type": "Movie", "ProductionYear": 2024},
					},
					"TotalRecordCount": 1,
				}, dest)
			case "/Items/" + soleFilmID:
				if params.Get("UserId") == "u-hidden" {
					return &jf.APIError{StatusCode: 404, Body: "not visible"}
				}
				return jsonInto(map[string]any{
					"Id": soleFilmID, "Name": "Harbor: Part Two", "Type": "Movie", "ProductionYear": 2024,
					"RunTimeTicks": int64(7200) * jf.TicksPerSecond,
					"UserData": map[string]any{
						"Played":                false,
						"PlaybackPositionTicks": int64(3024) * jf.TicksPerSecond,
						"PlayedPercentage":      42.0,
						"LastPlayedDate":        "2026-05-01T19:30:00Z",
					},
				}, dest)
			}
			return nil
		},
	}

	statusOut := structured[jf.PlaybackStatsOutput](t, callTool(t, statusMC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "Harbor",
	}))
	if statusOut.ItemSummary == nil || statusOut.ItemSummary.Year != 2024 || statusOut.ItemSummary.Name != "Harbor: Part Two" || statusOut.ItemSummary.RequestedTitle != "Harbor" || statusOut.ItemSummary.MatchType != "sole_partial_match" {
		t.Fatalf("item_summary = %+v, want Harbor: Part Two (2024) sole_partial_match", statusOut.ItemSummary)
	}
	if !strings.Contains(statusOut.ActionScope, "exact title 'Harbor' is not in the library") {
		t.Errorf("action_scope = %q, want partial-match disclosure first", statusOut.ActionScope)
	}
	if !hasNote(statusOut.Notes, "resolved sole partial match") {
		t.Errorf("expected sole partial match note, got: %v", statusOut.Notes)
	}
	if !hasNote(statusOut.Notes, "RestrictedUser") {
		t.Errorf("expected unread-users note naming RestrictedUser, got: %v", statusOut.Notes)
	}
	if statusOut.Users == nil || len(*statusOut.Users) != 1 {
		t.Fatalf("users = %+v, want 1 readable user", statusOut.Users)
	}
	u0 := (*statusOut.Users)[0]
	if !u0.IsCaller || u0.Progress != "42% (50:24)" || u0.LastPlayed != "2026-05-01T19:30:00Z" {
		t.Errorf("user[0] = %+v, want is_caller=true progress='42%% (50:24)' and last_played='2026-05-01T19:30:00Z'", u0)
	}

	// Per-user 500 error in played_status fails closed instead of pretending the library is hidden.
	err500MC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": "u-1", "Name": "UserA"}}, dest)
			case "/Items/" + soleFilmID:
				if params.Get("UserId") == "u-1" {
					return &jf.APIError{StatusCode: 500, Body: "db offline"}
				}
				return jsonInto(map[string]any{"Id": soleFilmID, "Name": "Harbor", "Type": "Movie"}, dest)
			}
			return nil
		},
	}
	res500 := callTool(t, err500MC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": soleFilmID,
	})
	if !res500.IsError {
		t.Errorf("expected 500 per-user error to return isError, got: %s", resultText(t, res500))
	}

	// Failed Series episode count emits an explanatory note.
	epErrMC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": "u-1", "Name": "UserA"}}, dest)
			case "/Items/" + seriesID:
				return jsonInto(map[string]any{"Id": seriesID, "Name": "Harbor Nights", "Type": "Series"}, dest)
			case "/Items":
				if params.Get("ParentId") == seriesID {
					return &jf.APIError{StatusCode: 502, Body: "bad gateway"}
				}
			}
			return nil
		},
	}
	epErrOut := structured[jf.PlaybackStatsOutput](t, callTool(t, epErrMC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": seriesID,
	}))
	if !hasNote(epErrOut.Notes, "Could not count episodes") {
		t.Errorf("expected failed episode count note, got: %v", epErrOut.Notes)
	}

	// 2. playback_history: device + played_at extraction (including titles containing ' on '), Overview stripped,
	//    activity-log 403 error way-out text, and activity-log cap note.
	histMC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": userAID, "Name": "UserA"}}, dest)
			case "/Items":
				if strings.Contains(params.Get("Fields"), "Overview") {
					t.Errorf("playback_history must not request Fields=Overview, got %q", params.Get("Fields"))
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id": "m-on", "Name": "Night on the Pier", "Type": "Movie", "Overview": "Long plot summary",
							"UserData": map[string]any{"Played": true, "PlayCount": 1, "LastPlayedDate": "2026-04-12T20:00:00Z"},
						},
					},
					"TotalRecordCount": 5,
				}, dest)
			case "/System/ActivityLog/Entries":
				many := make([]map[string]any, 0, jf.ActivityLogLookback)
				many = append(many, map[string]any{
					"Type": "VideoPlaybackStopped", "UserId": userAID, "ItemId": "m-on",
					"Date": "2026-04-12T20:01:00Z",
					"Name": "UserA has finished playing Night on the Pier on Living Room Box",
				})
				for len(many) < jf.ActivityLogLookback {
					many = append(many, map[string]any{"Type": "VideoPlaybackStopped", "UserId": "other-user", "ItemId": "other-item"})
				}
				return jsonInto(map[string]any{"Items": many, "TotalRecordCount": jf.ActivityLogLookback + 20}, dest)
			}
			return nil
		},
	}
	histOut := structured[jf.PlaybackStatsOutput](t, callTool(t, histMC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "playback_history",
		"user_id": "UserA",
		"limit":   1,
	}))
	if histOut.History == nil || len(*histOut.History) != 1 {
		t.Fatalf("history = %+v, want 1 item", histOut.History)
	}
	h0 := (*histOut.History)[0]
	if h0.Device != "Living Room Box" || h0.PlayedAt != "2026-04-12T20:01:00Z" || h0.Overview != "" {
		t.Errorf("history[0] = %+v, want device='Living Room Box', played_at='2026-04-12T20:01:00Z', empty overview", h0)
	}
	if !hasNote(histOut.Notes, "Increase limit") || !hasNote(histOut.Notes, "most recent activity entries") {
		t.Errorf("expected Increase limit and activity-cap notes, got: %v", histOut.Notes)
	}

	// Activity-log 403 on verified_only=true gives administrator + verified_only=false guidance; verified_only=false falls back with note.
	act403MC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Users/test-user-id":
				return jsonInto(map[string]any{"Id": "test-user-id", "Name": "CallerUser"}, dest)
			case "/Items":
				return jsonInto(map[string]any{
					"Items":            []map[string]any{{"Id": "m-1", "Name": "Signal Harbor", "Type": "Movie", "UserData": map[string]any{"Played": true}}},
					"TotalRecordCount": 1,
				}, dest)
			case "/System/ActivityLog/Entries":
				return &jf.APIError{StatusCode: 403, Body: "Forbidden"}
			}
			return nil
		},
	}
	act403Err := callTool(t, act403MC, "monitor-media", "jellyfin_playback_stats", map[string]any{"action": "playback_history"})
	if !act403Err.IsError || !strings.Contains(resultText(t, act403Err), "verified_only=false") || !strings.Contains(resultText(t, act403Err), "administrator") {
		t.Errorf("expected administrator + verified_only=false error, got: %s", resultText(t, act403Err))
	}
	act403Unver := structured[jf.PlaybackStatsOutput](t, callTool(t, act403MC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":        "playback_history",
		"verified_only": false,
	}))
	if !hasNote(act403Unver.Notes, "Playback could not be verified") {
		t.Errorf("expected verification fallback note, got: %v", act403Unver.Notes)
	}

	// 3. most_played separates PlayCount=0 marked-only items from actual PlayCount>0 plays and states all-time scope.
	mpMC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "u-a", "Name": "UserA"},
					{"Id": "u-b", "Name": "UserB"},
				}, dest)
			case "/Items":
				if params.Get("UserId") == "u-a" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "m-real", "Name": "Real Watch", "Type": "Movie", "UserData": map[string]any{"Played": true, "PlayCount": 2}},
							{"Id": "m-tick", "Name": "Hand Ticked", "Type": "Movie", "UserData": map[string]any{"Played": true, "PlayCount": 0}},
						},
						"TotalRecordCount": 2,
					}, dest)
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "m-tick", "Name": "Hand Ticked", "Type": "Movie", "UserData": map[string]any{"Played": true, "PlayCount": 0}},
					},
					"TotalRecordCount": 1,
				}, dest)
			}
			return nil
		},
	}
	mpOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mpMC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action": "most_played",
	}))
	if mpOut.MostPlayed == nil || len(*mpOut.MostPlayed) != 2 {
		t.Fatalf("most_played = %+v, want 2 entries", mpOut.MostPlayed)
	}
	if (*mpOut.MostPlayed)[0].ID != "m-real" || (*mpOut.MostPlayed)[0].UsersPlayed != 1 || (*mpOut.MostPlayed)[0].TotalPlays != 2 {
		t.Errorf("most_played[0] = %+v, want Real Watch users_played=1 total_plays=2", (*mpOut.MostPlayed)[0])
	}
	if (*mpOut.MostPlayed)[1].ID != "m-tick" || (*mpOut.MostPlayed)[1].UsersPlayed != 0 || (*mpOut.MostPlayed)[1].MarkedOnlyUsers != 2 || (*mpOut.MostPlayed)[1].TotalPlays != 0 {
		t.Errorf("most_played[1] = %+v, want Hand Ticked users_played=0 marked_only_users=2 total_plays=0", (*mpOut.MostPlayed)[1])
	}
	if !hasNote(mpOut.Notes, "all-time") || !hasNote(mpOut.Notes, "marked_only_users") {
		t.Errorf("expected all-time and marked_only_users notes, got: %v", mpOut.Notes)
	}

	// 4. unwatched_by_all excludes /UserItems/Resume in-progress items, drops Overview, and notes caller library visibility.
	uwMC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "test-user-id", "Name": "CallerUser"},
					{"Id": "u-b", "Name": "UserB"},
				}, dest)
			case "/UserItems/Resume":
				if params.Get("UserId") == "u-b" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "m-started", "Name": "Halfway Film", "Type": "Movie", "UserData": map[string]any{"Played": false, "PlaybackPositionTicks": int64(600) * jf.TicksPerSecond}},
						},
						"TotalRecordCount": 1,
					}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
			case "/Items":
				if params.Get("IsPlayed") == "true" {
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				}
				if strings.Contains(params.Get("Fields"), "Overview") {
					t.Errorf("unwatched_by_all must not request Overview, got %q", params.Get("Fields"))
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "m-started", "Name": "Halfway Film", "Type": "Movie", "Overview": "Plot"},
						{"Id": "m-untouched", "Name": "Untouched Film", "Type": "Movie", "Overview": "Plot"},
					},
					"TotalRecordCount": 2,
				}, dest)
			}
			return nil
		},
	}
	uwOut := structured[jf.PlaybackStatsOutput](t, callTool(t, uwMC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action": "unwatched_by_all",
	}))
	if uwOut.Unwatched == nil || len(*uwOut.Unwatched) != 1 || (*uwOut.Unwatched)[0].ID != "m-untouched" || (*uwOut.Unwatched)[0].Overview != "" {
		t.Fatalf("unwatched = %+v, want only m-untouched with empty Overview", uwOut.Unwatched)
	}
	if !hasNote(uwOut.Notes, "Excluded 1 in-progress item") || !hasNote(uwOut.Notes, "visible to 'CallerUser'") {
		t.Errorf("expected in-progress exclusion and caller visibility notes, got: %v", uwOut.Notes)
	}
}

func TestPlaybackStats_DateWindowHouseholdHistoryItemFilterSubsetAndCatalogFilters(t *testing.T) {
	const (
		userA = "88112233445566778899aabbccddeeff"
		userB = "99112233445566778899aabbccddeeff"
		film1 = "10000000000000000000000000000001"
		film2 = "20000000000000000000000000000002"
	)

	// non-admin 403 on activity log with verified_only=true fails before fetching /Items and names administrator + verified_only=false.
	itemsFetched := 0
	nonAdminMC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Users/test-user-id":
				return jsonInto(map[string]any{"Id": "test-user-id", "Name": "Sam"}, dest)
			case "/Users":
				return &jf.APIError{StatusCode: 403, Body: "Forbidden"}
			case "/System/ActivityLog/Entries":
				return &jf.APIError{StatusCode: 403, Body: "Forbidden"}
			case "/Items":
				itemsFetched++
			}
			return nil
		},
	}
	nonAdminRes := callTool(t, nonAdminMC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action": "playback_history",
	})
	if !nonAdminRes.IsError || !strings.Contains(resultText(t, nonAdminRes), "not an administrator") || !strings.Contains(resultText(t, nonAdminRes), "verified_only=false") || itemsFetched != 0 {
		t.Errorf("non-admin verified_only=true: itemsFetched=%d text=%s", itemsFetched, resultText(t, nonAdminRes))
	}
	// non-admin username lookup returns clear access-mode error.
	nonAdminUser := callTool(t, nonAdminMC, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":        "playback_history",
		"user_id":       "OtherPerson",
		"verified_only": false,
	})
	if !nonAdminUser.IsError || !strings.Contains(resultText(t, nonAdminUser), "cannot list users") {
		t.Errorf("non-admin username error = %s", resultText(t, nonAdminUser))
	}

	// date windows, household user_id='all', single-item history + played_status actual_playback, genres/is_4k/sort_by/user_ids, and zero wasted /Items/<title> 400 probe.
	var directTitleProbe int
	var lastCatalogParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Users":
				return jsonInto([]map[string]any{
					{"Id": userA, "Name": "Maya"},
					{"Id": userB, "Name": "Leo"},
				}, dest)
			case endpoint == "/System/ActivityLog/Entries":
				allAct := []map[string]any{
					{
						"Type":          "VideoPlaybackStopped",
						"UserId":        userA,
						"ItemId":        film1,
						"Date":          "2026-11-18T20:00:00Z",
						"Name":          "Maya has finished playing Harbor Light on Living Room Box",
						"ShortOverview": "Jellyfin tvOS",
					},
					{
						"Type":   "VideoPlaybackStopped",
						"UserId": userB,
						"ItemId": film2,
						"Date":   "2026-10-01T20:00:00Z",
						"Name":   "Leo has finished playing Old Chronicle on Bedroom Box",
					},
				}
				var filteredAct []map[string]any
				wantItemID := params.Get("ItemId")
				minD, hasMin := jf.ParseTime(params.Get("MinDate"))
				maxD, hasMax := jf.ParseTime(params.Get("MaxDate"))
				for _, e := range allAct {
					if wantItemID != "" && jf.NormalizeID(jf.GetString(e, "ItemId")) != jf.NormalizeID(wantItemID) {
						continue
					}
					if hasMin || hasMax {
						t, ok := jf.ParseTime(jf.GetString(e, "Date"))
						if !ok || (hasMin && t.Before(minD)) || (hasMax && t.After(maxD)) {
							continue
						}
					}
					filteredAct = append(filteredAct, e)
				}
				return jsonInto(map[string]any{
					"Items":            filteredAct,
					"TotalRecordCount": len(filteredAct),
				}, dest)
			case endpoint == "/Items/"+film1:
				played := params.Get("UserId") == userA || params.Get("UserId") == userB
				return jsonInto(map[string]any{
					"Id": film1, "Name": "Harbor Light", "Type": "Movie", "ProductionYear": 2023,
					"UserData": map[string]any{"Played": played, "PlayCount": 1, "LastPlayedDate": "2026-11-18T20:00:00Z"},
				}, dest)
			case strings.HasPrefix(endpoint, "/Items/"):
				directTitleProbe++
				return &jf.APIError{StatusCode: 400, Body: "invalid GUID"}
			case endpoint == "/UserItems/Resume":
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
			case endpoint == "/Items":
				if params.Get("IsPlayed") == "true" {
					if params.Get("UserId") == userB {
						return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
					}
					return jsonInto(map[string]any{
						"Items": []map[string]any{{
							"Id": film1, "Name": "Harbor Light", "Type": "Movie", "ProductionYear": 2023,
							"Genres":   []any{"Horror", "Sci-Fi"},
							"UserData": map[string]any{"Played": true, "PlayCount": 2, "LastPlayedDate": "2026-11-18T20:00:00Z"},
						}},
						"TotalRecordCount": 1,
					}, dest)
				}
				if params.Get("SortBy") != "" && params.Get("Filters") == "" {
					lastCatalogParams = params
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id": film1, "Name": "Harbor Light", "Type": "Movie", "ProductionYear": 2023,
							"Genres":          []any{"Horror", "Sci-Fi"},
							"CommunityRating": 8.6,
							"UserData":        map[string]any{"Played": params.Get("UserId") == userA, "PlayCount": 2, "LastPlayedDate": "2026-11-18T20:00:00Z"},
						},
						{
							"Id": film2, "Name": "Old Chronicle", "Type": "Movie", "ProductionYear": 2019,
							"Genres":          []any{"Horror"},
							"CommunityRating": 9.1,
							"UserData":        map[string]any{"Played": false, "PlayCount": 0},
						},
					},
					"TotalRecordCount": 2,
				}, dest)
			}
			return nil
		},
	}

	// played_status by title ("Harbor Light") skips /Items/Harbor Light probe and reports actual_playback=true for Maya and false for Leo.
	psOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "Harbor Light",
	}))
	if directTitleProbe != 0 {
		t.Errorf("expected 0 direct /Items/<title> probes on title with space, got %d", directTitleProbe)
	}
	if psOut.Users == nil || len(*psOut.Users) != 2 {
		t.Fatalf("played_status users = %+v", psOut.Users)
	}
	if (*psOut.Users)[0].ActualPlayback == nil || !*(*psOut.Users)[0].ActualPlayback {
		t.Errorf("Maya actual_playback = %v, want true", (*psOut.Users)[0].ActualPlayback)
	}
	if (*psOut.Users)[1].ActualPlayback == nil || *(*psOut.Users)[1].ActualPlayback {
		t.Errorf("Leo actual_playback = %v, want false (ticked manually)", (*psOut.Users)[1].ActualPlayback)
	}

	// household playback_history with user_id='all' and min_date/max_date returns only November play with user="Maya" and device="Living Room Box".
	hhOut := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":   "playback_history",
		"user_id":  "all",
		"min_date": "2026-11-01",
		"max_date": "2026-11-30",
	}))
	if hhOut.History == nil || len(*hhOut.History) != 1 || (*hhOut.History)[0].User != "Maya" || (*hhOut.History)[0].Device != "Living Room Box" {
		t.Fatalf("household windowed history = %+v", hhOut.History)
	}

	// single-item playback_history with item_id filters cleanly.
	singleHist := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":  "playback_history",
		"user_id": "Maya",
		"item_id": film1,
	}))
	if singleHist.History == nil || len(*singleHist.History) != 1 || (*singleHist.History)[0].ID != film1 {
		t.Errorf("single-item history = %+v", singleHist.History)
	}

	// most_played rejects min_date and points to playback_history user_id='all'.
	datedMost := callTool(t, mc, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":   "most_played",
		"min_date": "2026-01-01",
	})
	if !datedMost.IsError || !strings.Contains(resultText(t, datedMost), "lifetime PlayCount") {
		t.Errorf("expected most_played min_date error, got: %s", resultText(t, datedMost))
	}

	// unwatched_by_all with user_ids=["Leo"], genres="Horror", is_4k=true, sort_by="CommunityRating".
	uwFiltered := structured[jf.PlaybackStatsOutput](t, callTool(t, mc, "monitor-media", "jellyfin_playback_stats", map[string]any{
		"action":   "unwatched_by_all",
		"user_ids": []any{"Leo"},
		"genres":   "Horror",
		"is_4k":    true,
		"sort_by":  "CommunityRating",
	}))
	if lastCatalogParams.Get("Genres") != "Horror" || lastCatalogParams.Get("Is4K") != "true" || lastCatalogParams.Get("SortBy") != "CommunityRating" {
		t.Errorf("unwatched_by_all catalog params = %v", lastCatalogParams)
	}
	if uwFiltered.Unwatched == nil || len(*uwFiltered.Unwatched) != 2 || !strings.Contains(uwFiltered.ActionScope, "1 selected user (Leo)") {
		t.Errorf("unwatched_by_all subset output = %+v scope=%q", uwFiltered.Unwatched, uwFiltered.ActionScope)
	}
}
