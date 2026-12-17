package tools_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// analyticsGetCall records one Get request made through mockClient.
type analyticsGetCall struct {
	endpoint string
	userID   string
}

func TestAnalytics_ListActionsQueryItemsWithUserID(t *testing.T) {
	for _, action := range []string{
		"library_stats",
		"library_size",
		"size_report",
		"codec_report",
		"never_played",
		"recently_added",
		"duplicate_check",
	} {
		t.Run(action, func(t *testing.T) {
			var calls []analyticsGetCall
			mc := &mockClient{
				getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
					calls = append(calls, analyticsGetCall{endpoint: endpoint, userID: params.Get("UserId")})
					return jsonInto(map[string]any{
						"Items":            []map[string]any{},
						"TotalRecordCount": 0,
					}, dest)
				},
			}

			result := callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": action})
			if result.IsError {
				t.Fatalf("unexpected error result: %s", resultText(t, result))
			}
			if len(calls) == 0 {
				t.Fatal("expected at least one Get request")
			}
			for _, c := range calls {
				if c.endpoint != "/Items" {
					t.Errorf("endpoint = %q, want %q", c.endpoint, "/Items")
				}
				if c.userID != "test-user-id" {
					t.Errorf("UserId query parameter = %q, want %q", c.userID, "test-user-id")
				}
			}
		})
	}
}

func TestAnalytics_DuplicateCheck_ItemsEndpoint(t *testing.T) {
	var calls []analyticsGetCall
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			calls = append(calls, analyticsGetCall{endpoint: endpoint, userID: params.Get("UserId")})
			if endpoint == "/Library/VirtualFolders" {
				return jsonInto([]map[string]any{
					{"Name": "Movies", "ItemId": "lib-movies", "Locations": []string{"/media"}},
				}, dest)
			}
			return jsonInto(map[string]any{
				"Items": []map[string]any{
					{"Id": "movie-1", "Name": "Test Movie", "ProductionYear": 2001, "Path": "/media/a/test-movie.mkv"},
					{"Id": "movie-2", "Name": "Test Movie", "ProductionYear": 2001, "Path": "/media/b/test-movie.mkv"},
					{"Id": "movie-3", "Name": "Other Movie", "ProductionYear": 2002},
				},
				"TotalRecordCount": 3,
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "duplicate_check"})

	out := structured[jf.AnalyticsOutput](t, result)
	if out.Duplicates == nil || len(*out.Duplicates) != 1 {
		t.Errorf("expected one duplicate group, got: %+v", out.Duplicates)
	} else if g := (*out.Duplicates)[0]; g.Name != "Test Movie" || g.Year != 2001 || g.Count != 2 || len(g.Copies) != 2 || g.Copies[0].LibraryName != "Movies" {
		t.Errorf("duplicates[0] = %+v, want Test Movie (2001) with 2 copies in Movies", g)
	}
	if len(calls) != 2 || calls[0].endpoint != "/Items" || calls[0].userID != "test-user-id" || calls[1].endpoint != "/Library/VirtualFolders" {
		t.Errorf("requests = %+v, want /Items (test-user-id) then /Library/VirtualFolders", calls)
	}
}

func TestAnalytics_PlayedStatus_PerUserItemLookup(t *testing.T) {
	var calls []analyticsGetCall
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			uid := params.Get("UserId")
			calls = append(calls, analyticsGetCall{endpoint: endpoint, userID: uid})
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "user-a", "Name": "User A"},
					{"Id": "user-b", "Name": "User B"},
				}, dest)
			case "/Items/series-1":
				item := map[string]any{"Id": "series-1", "Name": "Test Series", "Type": "Series"}
				switch uid {
				case "user-a":
					item["UserData"] = map[string]any{"Played": true, "PlayCount": 2, "UnplayedItemCount": 0}
				case "user-b":
					item["UserData"] = map[string]any{"Played": false, "UnplayedItemCount": 6}
				}
				return jsonInto(item, dest)
			case "/Items":
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 10}, dest)
			}
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "series-1",
	})
	if result.IsError {
		t.Fatalf("unexpected error result: %s", resultText(t, result))
	}

	want := []analyticsGetCall{
		{endpoint: "/Users"},
		{endpoint: "/Items/series-1", userID: "test-user-id"},
		{endpoint: "/Items", userID: "test-user-id"},
		{endpoint: "/Items/series-1", userID: "user-a"},
		{endpoint: "/Items/series-1", userID: "user-b"},
	}
	if len(calls) != len(want) {
		t.Fatalf("got %d Get requests, want %d: %+v", len(calls), len(want), calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("request %d = %+v, want %+v", i, calls[i], want[i])
		}
	}

	out := structured[jf.PlaybackStatsOutput](t, result)
	if out.Users == nil || len(*out.Users) != 2 {
		t.Fatalf("users = %+v, want two", out.Users)
	}
	if b := (*out.Users)[1]; b.Name != "User B" || b.EpisodesPlayed == nil || *b.EpisodesPlayed != 4 || b.TotalEpisodes != 10 {
		t.Errorf("users[1] = %+v, want User B with 4 of 10 episodes played", b)
	}
}

// recentLibrary holds total items, newest first. The first recent items were
// created an hour apart starting an hour ago; the rest were created more than
// 40 days ago.
func recentLibrary(recent, total int) *createdLibrary {
	now := time.Now().UTC()
	lib := &createdLibrary{}
	for i := range total {
		created := now.Add(-time.Duration(i+1) * time.Hour)
		if i >= recent {
			created = now.AddDate(0, 0, -40).Add(-time.Duration(i) * time.Hour)
		}
		lib.items = append(lib.items, map[string]any{
			"Id":          fmt.Sprintf("item-%d", i),
			"Name":        fmt.Sprintf("Test Movie %d", i),
			"Type":        "Movie",
			"DateCreated": created.Format("2006-01-02T15:04:05.0000000Z"),
		})
	}
	return lib
}

func TestAnalytics_RecentlyAdded_CountsTheWindowAndStops(t *testing.T) {
	lib := recentLibrary(210, 1000)
	result := callTool(t, lib.client(), "", "jellyfin_analytics", map[string]any{
		"action": "recently_added",
		"days":   30,
		"limit":  5,
	})
	out := structured[jf.AnalyticsOutput](t, result)
	if out.TotalCount == nil || *out.TotalCount != 210 || out.Shown == nil || *out.Shown != 5 || out.Items == nil || len(*out.Items) != 5 {
		t.Fatalf("want total_count 210, shown 5, and 5 items, got %+v", out)
	}
	if got := analyticsItemIDs(out); got[0] != "item-0" || got[4] != "item-4" {
		t.Errorf("items = %v, want item-0 through item-4", got)
	}
	if !hasNote(out.Notes, "More results available") {
		t.Errorf("expected a note that more results are available, got: %v", out.Notes)
	}

	var starts []string
	for _, q := range lib.requests {
		starts = append(starts, q.Get("StartIndex"))
		if q.Has("MinDateCreated") {
			t.Errorf("sent MinDateCreated, which /Items does not have: %v", q)
		}
		if q.Get("SortBy") != "DateCreated" || q.Get("SortOrder") != "Descending" {
			t.Errorf("SortBy=%q SortOrder=%q, want DateCreated Descending", q.Get("SortBy"), q.Get("SortOrder"))
		}
	}
	// Item 210 is the first outside the window; it is on the second page.
	if want := []string{"0", "200"}; !slices.Equal(starts, want) {
		t.Errorf("requested pages at StartIndex %v, want %v", starts, want)
	}
}

func TestAnalytics_RecentlyAdded_UndatedItemDoesNotStop(t *testing.T) {
	lib := recentLibrary(3, 6)
	delete(lib.items[1], "DateCreated")
	result := callTool(t, lib.client(), "", "jellyfin_analytics", map[string]any{"action": "recently_added"})
	out := structured[jf.AnalyticsOutput](t, result)
	if out.TotalCount == nil || *out.TotalCount != 2 || out.Shown == nil || *out.Shown != 2 {
		t.Errorf("want total_count 2 and shown 2, got %+v", out)
	}
	if got, want := analyticsItemIDs(out), []string{"item-0", "item-2"}; !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v: the undated item is left out and the window still ends at item-3", got, want)
	}
	if out.UndatedCount != 1 {
		t.Errorf("undated_count = %d, want 1", out.UndatedCount)
	}
}

func TestAnalytics_RecentlyAdded_HintAtTheLimitCap(t *testing.T) {
	lib := recentLibrary(600, 700)
	defOut := structured[jf.AnalyticsOutput](t, callTool(t, lib.client(), "", "jellyfin_analytics", map[string]any{"action": "recently_added"}))
	if defOut.TotalCount == nil || *defOut.TotalCount != 600 || defOut.Shown == nil || *defOut.Shown != 50 {
		t.Errorf("default limit: want total_count 600 and shown 50, got %+v", defOut)
	}
	if !hasNote(defOut.Notes, "Increase limit (currently 50, at most 500)") {
		t.Errorf("default limit: expected Increase limit note, got: %v", defOut.Notes)
	}

	result := callTool(t, lib.client(), "", "jellyfin_analytics", map[string]any{"action": "recently_added", "limit": jf.MaxLimitCap})
	out := structured[jf.AnalyticsOutput](t, result)
	if out.TotalCount == nil || *out.TotalCount != 600 || out.Shown == nil || *out.Shown != 500 || out.Items == nil || len(*out.Items) != 500 {
		t.Errorf("want total_count 600 and shown 500, got %+v", out)
	}
	if !hasNote(out.Notes, "jellyfin_browse using min_date_created and start_index") {
		t.Errorf("expected a way past the limit cap, got: %v", out.Notes)
	}
	if hasNote(out.Notes, "Increase limit") {
		t.Errorf("suggested raising a limit that is already at its cap: %v", out.Notes)
	}
}

func TestAnalytics_RecentlyAdded_ReportsTheScanBound(t *testing.T) {
	lib := recentLibrary(jf.DefaultMaxItems+100, jf.DefaultMaxItems+100)
	result := callTool(t, lib.client(), "", "jellyfin_analytics", map[string]any{
		"action": "recently_added",
		"days":   365,
		"limit":  jf.MaxLimitCap,
	})
	out := structured[jf.AnalyticsOutput](t, result)
	if out.TotalCount == nil || *out.TotalCount != jf.DefaultMaxItems || !out.TotalIsLowerBound {
		t.Errorf("total_count = %v, total_is_lower_bound = %v, want %d and true", out.TotalCount, out.TotalIsLowerBound, jf.DefaultMaxItems)
	}
	if out.Shown == nil || *out.Shown != 500 {
		t.Errorf("shown = %v, want 500", out.Shown)
	}
}

func TestAnalytics_PlayedStatus_QueryValues(t *testing.T) {
	var episodeParent string
	var itemParams []url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": "user-a", "Name": "User A"}}, dest)
			case "/Items":
				if params.Get("SearchTerm") != "" {
					return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "series 1", "Name": "series 1", "Type": "Series"}}, "TotalRecordCount": 1}, dest)
				}
				episodeParent = params.Get("ParentId")
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 4}, dest)
			default:
				itemParams = append(itemParams, params)
				return jsonInto(map[string]any{"Id": "series 1", "Name": "Test Series", "Type": "Series"}, dest)
			}
		},
	}

	result := callTool(t, mc, "", "jellyfin_playback_stats", map[string]any{
		"action":  "played_status",
		"item_id": "series 1",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, result))
	}
	if episodeParent != "series 1" {
		t.Errorf("ParentId = %q, want the item ID as given; query values are encoded by the client", episodeParent)
	}
	for _, q := range itemParams {
		if q.Has("enableUserData") {
			t.Errorf("sent enableUserData, which GET /Items/{itemId} does not have: %v", q)
		}
	}
}

// never_played suggests a larger limit only while one is possible.
func TestAnalytics_NeverPlayedMoreResults(t *testing.T) {
	mc := &mockClient{getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
		limit, _ := strconv.Atoi(params.Get("Limit"))
		items := make([]map[string]any, limit)
		for i := range items {
			items[i] = map[string]any{"Id": fmt.Sprintf("item-%d", i), "Name": "Test Movie", "Type": "Movie"}
		}
		return jsonInto(map[string]any{"Items": items, "TotalRecordCount": 2000}, dest)
	}}
	for _, tt := range []struct {
		limit int
		want  string
	}{
		{10, "Increase limit (currently 10, at most 500)"},
		{jf.MaxLimitCap, "The limit is at its maximum of 500, so narrow with type or parent_id"},
	} {
		out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "never_played", "limit": tt.limit}))
		if !hasNote(out.Notes, tt.want) {
			t.Errorf("limit %d: want a note containing %q, got: %v", tt.limit, tt.want, out.Notes)
		}
	}
}

// A type whose count could not be read is named, so a smaller total is not
// mistaken for a complete one.
func TestAnalytics_LibraryStatsNamesUnreadTypes(t *testing.T) {
	mc := &mockClient{getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
		if params.Get("IncludeItemTypes") == "Series" {
			return errors.New("API error 500: boom")
		}
		return jsonInto(map[string]any{"TotalRecordCount": 3}, dest)
	}}
	out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "library_stats"}))
	if want := []string{"Series (API error 500: boom)"}; !slices.Equal(out.UnreadTypes, want) {
		t.Errorf("unread_types = %v, want %v", out.UnreadTypes, want)
	}
	if !hasNote(out.Notes, "Counts could not be read for: Series (API error 500: boom)") {
		t.Errorf("expected a note naming the unread type, got: %v", out.Notes)
	}
	if out.Stats == nil || slices.ContainsFunc(*out.Stats, func(c jf.TypeCount) bool { return c.Type == "Series" }) {
		t.Errorf("stats = %+v, want every type but Series", out.Stats)
	}
}

// analyticsItemIDs returns the IDs of an analytics result's items in order.
func analyticsItemIDs(out jf.AnalyticsOutput) []string {
	if out.Items == nil {
		return nil
	}
	ids := make([]string, 0, len(*out.Items))
	for _, it := range *out.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestAnalytics_CodecReport_ResolutionClasses(t *testing.T) {
	video := func(w, h int) map[string]any {
		return map[string]any{"Type": "Video", "Codec": "hevc", "Width": w, "Height": h}
	}
	items := []map[string]any{
		// 8K (4320p): 16:9, 4:3, and portrait
		{"Id": "m1", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(7680, 4320)}}}},
		{"Id": "m2", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(5760, 4320)}}}},
		{"Id": "m3", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(4320, 7680)}}}},
		// 4K (2160p): cropped scope, 4:3 UHD, 21:9 WUHD, and portrait
		{"Id": "m4", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(3832, 1596)}}}},
		{"Id": "m5", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(2880, 2160)}}}},
		{"Id": "m6", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(5120, 2160)}}}},
		{"Id": "m7", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(2160, 3840)}}}},
		// 1440p: QHD, 21:9 UWQHD, cropped 2560-wide, and portrait 1440p
		{"Id": "m8", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(2560, 1440)}}}},
		{"Id": "m9", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(3440, 1440)}}}},
		{"Id": "m10", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(2560, 1080)}}}},
		{"Id": "m11", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(1440, 2560)}}}},
		// 1080p: cropped scope, dual-axis crop, 4:3 Blu-ray, DCI 2K, portrait, and height-only
		{"Id": "m12", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(1918, 802)}}}},
		{"Id": "m13", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(1818, 994)}}}},
		{"Id": "m14", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(1440, 1080)}}}},
		{"Id": "m15", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(2048, 1080)}}}},
		{"Id": "m16", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(1080, 1920)}}}},
		{"Id": "m17", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(0, 1080)}}}},
		// 720p: cropped scope, 2:1 Univisium, 4:3 720p, and portrait
		{"Id": "m18", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(1280, 536)}}}},
		{"Id": "m19", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(1440, 720)}}}},
		{"Id": "m20", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(960, 720)}}}},
		{"Id": "m21", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(720, 1280)}}}},
		// 576p: PAL DVD, cropped PAL, square-pixel PAL 1024x576, and portrait
		{"Id": "m22", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(720, 576)}}}},
		{"Id": "m23", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(688, 568)}}}},
		{"Id": "m24", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(1024, 576)}}}},
		{"Id": "m25", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(576, 1024)}}}},
		// 480p: qHD 960x540, cropped widescreen DVD, 4:3 480p, and portrait
		{"Id": "m26", "MediaSources": []map[string]any{{"Container": "mp4", "MediaStreams": []map[string]any{video(960, 540)}}}},
		{"Id": "m27", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(720, 400)}}}},
		{"Id": "m28", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(640, 480)}}}},
		{"Id": "m29", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(480, 854)}}}},
		// SD (<480p): 360p, 352p, and portrait 360p
		{"Id": "m30", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(640, 360)}}}},
		{"Id": "m31", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(624, 352)}}}},
		{"Id": "m32", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(360, 640)}}}},
		// Unmeasured stream (0x0) is not bucketed; dual-layer file counts every video stream present.
		{"Id": "m33", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{video(0, 0)}}}},
		{"Id": "m34", "MediaSources": []map[string]any{{"Container": "mkv", "MediaStreams": []map[string]any{
			{"Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160, "VideoRange": "HDR", "VideoRangeType": "Unknown"},
			{"Type": "Video", "Codec": "hevc", "Width": 1920, "Height": 1080, "VideoRange": "Unknown", "VideoRangeType": "Unknown"},
		}}}},
	}

	mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
	}}

	out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "codec_report"}))
	if out.CodecReport == nil {
		t.Fatal("codec_report is nil")
	}
	want := map[string]int{
		"8K (4320p)": 3,
		"4K (2160p)": 5,
		"1440p":      4,
		"1080p":      7,
		"720p":       4,
		"576p":       4,
		"480p":       4,
		"SD (<480p)": 3,
	}
	if !maps.Equal(out.CodecReport.Resolutions, want) {
		t.Errorf("resolutions = %v, want %v", out.CodecReport.Resolutions, want)
	}
	wantRanges := map[string]int{"HDR": 1, "Unknown": 1}
	if !maps.Equal(out.CodecReport.VideoRanges, wantRanges) {
		t.Errorf("video_ranges = %v, want %v", out.CodecReport.VideoRanges, wantRanges)
	}
}

func TestAnalytics_CodecReport_RejectsContainerTypesWithoutNetwork(t *testing.T) {
	calls := 0
	mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
		calls++
		return nil
	}}

	for _, bad := range []string{"Series", "series", "Season", "MusicAlbum", "MusicArtist", "BoxSet", "Playlist", "Folder", "CollectionFolder", "Movie,Series", " , "} {
		res := callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "codec_report", "type": bad})
		if !res.IsError {
			t.Errorf("type=%q: expected an error result", bad)
		}
		if txt := resultText(t, res); !strings.Contains(txt, "Episode") && !strings.Contains(txt, "file-bearing") {
			t.Errorf("type=%q: error %q should point to file-bearing types", bad, txt)
		}
	}
	if calls != 0 {
		t.Errorf("made %d network calls for invalid codec_report types, want 0", calls)
	}

	var sentType string
	mcValid := &mockClient{getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
		sentType = params.Get("IncludeItemTypes")
		return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
	}}
	res := callTool(t, mcValid, "", "jellyfin_analytics", map[string]any{"action": "codec_report", "type": " Movie , Episode , movie "})
	if res.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, res))
	}
	if sentType != "Movie,Episode" {
		t.Errorf("IncludeItemTypes = %q, want %q", sentType, "Movie,Episode")
	}
}

func TestAnalytics_CodecReport_EmptyMovieDefaultNote(t *testing.T) {
	mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
	}}

	scoped := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "codec_report", "parent_id": "tv-lib"}))
	if !hasNote(scoped.Notes, "No Movie media files were found in this library") || !hasNote(scoped.Notes, "type=Episode") {
		t.Errorf("scoped empty notes = %v, want TV/music type hint", scoped.Notes)
	}

	unscoped := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "codec_report"}))
	if !hasNote(unscoped.Notes, "codec_report defaults to type=Movie") {
		t.Errorf("unscoped empty notes = %v, want default-Movie hint", unscoped.Notes)
	}

	explicit := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "codec_report", "type": "Episode", "parent_id": "tv-lib"}))
	if len(explicit.Notes) != 0 {
		t.Errorf("explicit type=Episode empty notes = %v, want none", explicit.Notes)
	}
}

func TestAnalytics_DuplicateCheck_EpisodeKeysBySeriesSeasonEpisode(t *testing.T) {
	items := []map[string]any{
		// Same generic title + year across different shows: NOT duplicates.
		{"Id": "ep-a1", "Type": "Episode", "SeriesId": "series-a", "SeriesName": "Signal Fires", "ParentIndexNumber": 1, "IndexNumber": 1, "Name": "Pilot", "ProductionYear": 2022, "Path": "/tv/Signal Fires/S01E01.mkv"},
		{"Id": "ep-b1", "Type": "Episode", "SeriesId": "series-b", "SeriesName": "Harbor Watch", "ParentIndexNumber": 1, "IndexNumber": 1, "Name": "Pilot", "ProductionYear": 2022, "Path": "/tv/Harbor Watch/S01E01.mkv"},
		// Same show, same scraped title + provider ID, different episode numbers: NOT duplicates.
		{"Id": "ep-a5", "Type": "Episode", "SeriesId": "series-a", "SeriesName": "Signal Fires", "ParentIndexNumber": 1, "IndexNumber": 5, "Name": "Part One", "ProductionYear": 2022, "ProviderIds": map[string]any{"Imdb": "tt90001"}, "Path": "/tv/Signal Fires/S01E05.mkv"},
		{"Id": "ep-a6", "Type": "Episode", "SeriesId": "series-a", "SeriesName": "Signal Fires", "ParentIndexNumber": 1, "IndexNumber": 6, "Name": "Part One", "ProductionYear": 2022, "ProviderIds": map[string]any{"Imdb": "tt90001"}, "Path": "/tv/Signal Fires/S01E06.mkv"},
		// Same show, season, and episode under two titles: TRUE duplicates.
		{"Id": "ep-a2-1080", "Type": "Episode", "SeriesId": "series-a", "SeriesName": "Signal Fires", "ParentIndexNumber": 1, "IndexNumber": 2, "Name": "Chapter Two", "ProductionYear": 2022, "Path": "/tv/Signal Fires/S01E02-1080p.mkv"},
		{"Id": "ep-a2-2160", "Type": "Episode", "SeriesId": "series-a", "SeriesName": "Signal Fires", "ParentIndexNumber": 1, "IndexNumber": 2, "Name": "Episode 2", "ProductionYear": 2022, "Path": "/tv/Signal Fires/S01E02-2160p.mkv"},
		// Unnumbered specials across different shows: NOT duplicates; within same show: possible duplicates.
		{"Id": "sp-a1", "Type": "Episode", "SeriesId": "series-a", "SeriesName": "Signal Fires", "Name": "Behind the Scenes", "ProductionYear": 2022, "Path": "/tv/Signal Fires/Special-1.mkv"},
		{"Id": "sp-a2", "Type": "Episode", "SeriesId": "series-a", "SeriesName": "Signal Fires", "Name": "Behind the Scenes", "ProductionYear": 2022, "Path": "/tv/Signal Fires/Special-2.mkv"},
		{"Id": "sp-b1", "Type": "Episode", "SeriesId": "series-b", "SeriesName": "Harbor Watch", "Name": "Behind the Scenes", "ProductionYear": 2022, "Path": "/tv/Harbor Watch/Special-1.mkv"},
	}
	mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
	}}

	out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "duplicate_check", "type": "Episode"}))
	if out.ItemType != "Episode" || out.ItemsScanned == nil || *out.ItemsScanned != len(items) {
		t.Fatalf("item_type=%q items_scanned=%v, want Episode and %d", out.ItemType, out.ItemsScanned, len(items))
	}
	if out.Duplicates == nil || len(*out.Duplicates) != 2 {
		t.Fatalf("duplicates = %+v, want 2 groups", out.Duplicates)
	}
	g0 := (*out.Duplicates)[0]
	if g0.SeriesName != "Signal Fires" || g0.Season == nil || *g0.Season != 1 || g0.Episode == nil || *g0.Episode != 2 || g0.MatchRule != "series_season_episode" || g0.Count != 2 {
		t.Errorf("group[0] = %+v, want Signal Fires S01E02 (series_season_episode, 2 copies)", g0)
	}
	if len(g0.Copies) != 2 || g0.Copies[0].SeriesName != "Signal Fires" || g0.Copies[0].Season == nil || *g0.Copies[0].Season != 1 || g0.Copies[0].Episode == nil || *g0.Copies[0].Episode != 2 {
		t.Errorf("group[0].Copies = %+v, want series/season/episode populated", g0.Copies)
	}
	g1 := (*out.Duplicates)[1]
	if g1.SeriesName != "Signal Fires" || g1.MatchRule != "possible_series_title" || g1.Count != 2 {
		t.Errorf("group[1] = %+v, want Signal Fires unnumbered special (possible_series_title, 2 copies)", g1)
	}
}

func TestAnalytics_DuplicateCheck_MoviesMatchProviderIDsAndIgnoreCollections(t *testing.T) {
	items := []map[string]any{
		// Same Tmdb ID under localized vs English titles: provider_id match.
		{"Id": "m-1", "Type": "Movie", "Name": "Harbor Drift", "ProductionYear": 2020, "ProviderIds": map[string]any{"Tmdb": "9001", "TmdbCollection": "555"}, "Path": "/movies/Harbor Drift (2020)/1080p.mkv"},
		{"Id": "m-2", "Type": "Movie", "Name": "Drift at Harbor", "ProductionYear": 2020, "ProviderIds": map[string]any{"Tmdb": "9001"}, "Path": "/movies/Harbor Drift (2020)/2160p.mkv"},
		// Sequels sharing only TmdbCollection: NOT duplicates.
		{"Id": "m-3", "Type": "Movie", "Name": "Signal One", "ProductionYear": 2018, "ProviderIds": map[string]any{"Tmdb": "101", "TmdbCollection": "555"}, "Path": "/movies/Signal One.mkv"},
		{"Id": "m-4", "Type": "Movie", "Name": "Signal Two", "ProductionYear": 2021, "ProviderIds": map[string]any{"Tmdb": "102", "TmdbCollection": "555"}, "Path": "/movies/Signal Two.mkv"},
		// Same title + year with conflicting Imdb IDs: NOT duplicates.
		{"Id": "m-5", "Type": "Movie", "Name": "Crossings", "ProductionYear": 2019, "ProviderIds": map[string]any{"Imdb": "tt0001"}, "Path": "/movies/Crossings-A.mkv"},
		{"Id": "m-6", "Type": "Movie", "Name": "Crossings", "ProductionYear": 2019, "ProviderIds": map[string]any{"Imdb": "tt0002"}, "Path": "/movies/Crossings-B.mkv"},
		// Same title + year where only one copy was scraped: possible_title_year match.
		{"Id": "m-7", "Type": "Movie", "Name": "Quiet Harbor", "ProductionYear": 2015, "ProviderIds": map[string]any{"Tmdb": "777"}, "Path": "/movies/Quiet Harbor-1.mkv"},
		{"Id": "m-8", "Type": "Movie", "Name": "Quiet Harbor", "ProductionYear": 2015, "Path": "/movies/Quiet Harbor-2.mkv"},
	}
	mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
	}}

	out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "duplicate_check"}))
	if out.Duplicates == nil || len(*out.Duplicates) != 2 {
		t.Fatalf("duplicates = %+v, want 2 groups", out.Duplicates)
	}
	rules := map[string]string{}
	for _, g := range *out.Duplicates {
		rules[g.Name] = g.MatchRule
	}
	if rules["Harbor Drift"] != "provider_id" {
		t.Errorf("Harbor Drift match_rule = %q, want provider_id (rules=%v)", rules["Harbor Drift"], rules)
	}
	if rules["Quiet Harbor"] != "possible_title_year" {
		t.Errorf("Quiet Harbor match_rule = %q, want possible_title_year (rules=%v)", rules["Quiet Harbor"], rules)
	}
}

func TestAnalytics_NeverPlayed_ExcludesStartedSeriesAndInProgressItems(t *testing.T) {
	t.Run("movies exclude resumable and played items", func(t *testing.T) {
		movies := []map[string]any{
			{"Id": "m-unstarted-1", "Name": "Copper Tide", "Type": "Movie", "UserData": map[string]any{"Played": false, "PlaybackPositionTicks": 0}},
			{"Id": "m-resumable", "Name": "Glass Meridian", "Type": "Movie", "UserData": map[string]any{"Played": false, "PlaybackPositionTicks": 18000000000, "PlayedPercentage": 25.0}},
			{"Id": "m-restarted", "Name": "Paper Lanterns", "Type": "Movie", "UserData": map[string]any{"Played": false, "PlayCount": 1, "PlaybackPositionTicks": 0}},
			{"Id": "m-unstarted-2", "Name": "Winter Signal", "Type": "Movie"},
		}
		mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{"Items": movies, "TotalRecordCount": len(movies)}, dest)
		}}

		out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "never_played", "type": "Movie"}))
		if got, want := analyticsItemIDs(out), []string{"m-unstarted-1", "m-unstarted-2"}; !slices.Equal(got, want) {
			t.Errorf("items = %v, want %v", got, want)
		}
		if out.TotalCount == nil || *out.TotalCount != 2 || out.Shown == nil || *out.Shown != 2 {
			t.Errorf("total=%v shown=%v, want 2 and 2", out.TotalCount, out.Shown)
		}
		if out.ExcludedInProgress == nil || *out.ExcludedInProgress != 2 {
			t.Errorf("excluded_in_progress = %v, want 2", out.ExcludedInProgress)
		}
		if !hasNote(out.Notes, "excluded 2 in-progress items") {
			t.Errorf("notes = %v, want excluded count note", out.Notes)
		}
	})

	t.Run("series exclude partly watched and episode-resumable shows", func(t *testing.T) {
		series := []map[string]any{
			// Zero played and zero resumable episodes: keep.
			{"Id": "aaaaaaaa111111112222222233333333", "Name": "Signal Fires", "Type": "Series", "RecursiveItemCount": 10, "UserData": map[string]any{"Played": false, "UnplayedItemCount": 10}},
			// 3 of 8 episodes already watched: exclude.
			{"Id": "bbbbbbbb111111112222222233333333", "Name": "Harbor Watch", "Type": "Series", "RecursiveItemCount": 8, "UserData": map[string]any{"Played": false, "UnplayedItemCount": 5, "PlayedPercentage": 37.5}},
			// 0 completed episodes, but S01E01 is partway watched (resumable): exclude.
			{"Id": "cccccccc111111112222222233333333", "Name": "Quiet Engines", "Type": "Series", "RecursiveItemCount": 6, "UserData": map[string]any{"Played": false, "UnplayedItemCount": 6}},
		}
		mc := &mockClient{getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
			if params.Get("Filters") == "IsResumable" {
				return jsonInto(map[string]any{
					"Items":            []map[string]any{{"Id": "ep-1", "SeriesId": "cccccccc-1111-1111-2222-222233333333"}},
					"TotalRecordCount": 1,
				}, dest)
			}
			return jsonInto(map[string]any{"Items": series, "TotalRecordCount": len(series)}, dest)
		}}

		out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "never_played", "type": "Series"}))
		if got, want := analyticsItemIDs(out), []string{"aaaaaaaa111111112222222233333333"}; !slices.Equal(got, want) {
			t.Errorf("items = %v, want %v", got, want)
		}
		if out.TotalCount == nil || *out.TotalCount != 1 || out.ExcludedInProgress == nil || *out.ExcludedInProgress != 2 {
			t.Errorf("total=%v excluded=%v, want 1 and 2", out.TotalCount, out.ExcludedInProgress)
		}
		if !hasNote(out.Notes, "excluded 2 started or in-progress items") {
			t.Errorf("notes = %v, want series excluded note", out.Notes)
		}
	})
}

func TestAnalytics_LibrarySize_IncludesAllFileBearingTypesAndScopeNote(t *testing.T) {
	byType := map[string][]map[string]any{
		"Movie":     {{"Id": "m-1", "MediaSources": []map[string]any{{"Size": int64(2_000_000_000)}}}},
		"Video":     {{"Id": "v-1", "MediaSources": []map[string]any{{"Size": int64(1_000_000_000)}}}},
		"AudioBook": {{"Id": "ab-1", "MediaSources": []map[string]any{{"Size": int64(500_000_000)}}}},
		"Book":      {{"Id": "b-1", "MediaSources": []map[string]any{{"Size": int64(500_000_000)}}}},
	}
	var queried []string
	mc := &mockClient{getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
		typ := params.Get("IncludeItemTypes")
		queried = append(queried, typ)
		if params.Get("IsMissing") != "false" {
			t.Errorf("IncludeItemTypes=%s: IsMissing = %q, want false", typ, params.Get("IsMissing"))
		}
		items := byType[typ]
		return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
	}}

	out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "library_size"}))
	wantTypes := []string{"Movie", "Episode", "Audio", "MusicVideo", "Video", "AudioBook", "Book"}
	if !slices.Equal(queried, wantTypes) {
		t.Errorf("queried types = %v, want %v", queried, wantTypes)
	}
	if out.TotalFiles == nil || *out.TotalFiles != 4 || out.TotalSizeGB == nil || *out.TotalSizeGB != 4.0 || out.TotalSizeMB == nil || *out.TotalSizeMB != 4000 {
		t.Errorf("total_files=%v total_size_gb=%v total_size_mb=%v, want 4, 4.0, 4000", out.TotalFiles, out.TotalSizeGB, out.TotalSizeMB)
	}
	if out.ByType == nil || len(*out.ByType) != 4 {
		t.Fatalf("by_type = %+v, want 4 populated rows (Movie, Video, AudioBook, Book)", out.ByType)
	}
	if !hasNote(out.Notes, "Sums media file sizes and item runtimes across Movie, Episode, Audio, MusicVideo, Video, AudioBook, and Book items") || !hasNote(out.Notes, "0 files in Episode, Audio, and MusicVideo") || !hasNote(out.Notes, "free drive space") {
		t.Errorf("notes = %v, want media-file scope, zero-file types, and free-drive-space note", out.Notes)
	}
}

func TestAnalytics_ValidationStrayParamsAndTypeNormalization(t *testing.T) {
	calls := 0
	mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
		calls++
		return nil
	}}

	badCases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"user_id on library_stats", map[string]any{"action": "library_stats", "user_id": "reader_one"}, "only supported for never_played"},
		{"user_id on size_report", map[string]any{"action": "size_report", "user_id": "reader_one"}, "only supported for never_played"},
		{"days on never_played", map[string]any{"action": "never_played", "days": 7}, "days is only supported for recently_added"},
		{"days on library_size", map[string]any{"action": "library_size", "days": 14}, "days is only supported for recently_added"},
		{"limit on library_stats", map[string]any{"action": "library_stats", "limit": 10}, "limit is not supported for library_stats"},
		{"limit on library_size", map[string]any{"action": "library_size", "limit": 10}, "limit is not supported for library_size"},
		{"limit on codec_report", map[string]any{"action": "codec_report", "limit": 10}, "limit is not supported for codec_report"},
		{"typo type on library_stats", map[string]any{"action": "library_stats", "type": "Movies"}, "Invalid type"},
		{"typo type on never_played", map[string]any{"action": "never_played", "type": "Movies"}, "Invalid type"},
		{"typo type on recently_added", map[string]any{"action": "recently_added", "type": "Movies"}, "Invalid type"},
		{"typo type on duplicate_check", map[string]any{"action": "duplicate_check", "type": "Movies"}, "Invalid type"},
		{"container type on library_size", map[string]any{"action": "library_size", "type": "Series"}, "file-bearing"},
		{"container type on size_report", map[string]any{"action": "size_report", "type": "BoxSet"}, "size_report supports Series"},
		{"typo type on codec_report", map[string]any{"action": "codec_report", "type": "Movies"}, "codec_report type must be"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, mc, "", "jellyfin_analytics", tc.args)
			if !res.IsError {
				t.Fatalf("expected error result, got: %s", resultText(t, res))
			}
			if txt := resultText(t, res); !strings.Contains(txt, tc.want) {
				t.Errorf("error = %q, want substring %q", txt, tc.want)
			}
		})
	}
	if calls != 0 {
		t.Errorf("network calls on validation failures = %d, want 0", calls)
	}

	// Schema bounds reject out-of-range limit and days before reaching the handler.
	cs := newTestSession(t, mc, "")
	for _, bad := range []map[string]any{
		{"action": "size_report", "limit": 0},
		{"action": "size_report", "limit": 501},
		{"action": "recently_added", "days": 0},
		{"action": "recently_added", "days": 4000},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_analytics", Arguments: bad})
		if err == nil && (res == nil || !res.IsError) {
			t.Errorf("args %v: expected schema bound error", bad)
		}
	}
}

func TestAnalytics_SizeReport_SeriesCaseInsensitiveMultiTypeAndMovieAttrs(t *testing.T) {
	episodesAndMovies := []map[string]any{
		{
			"Id": "ep-1", "Name": "Pilot", "Type": "Episode", "SeriesId": "s-1", "SeriesName": "Signal Fires",
			"MediaSources": []map[string]any{{"Size": int64(2_000_000_000)}},
		},
		{
			"Id": "ep-2", "Name": "Second", "Type": "Episode", "SeriesId": "s-1", "SeriesName": "Signal Fires",
			"MediaSources": []map[string]any{{"Size": int64(3_000_000_000)}, {"Size": int64(0)}},
		},
		{
			"Id": "m-1", "Name": "Copper Tide", "Type": "Movie",
			"UserData": map[string]any{"Played": false, "PlaybackPositionTicks": 600000000},
			"MediaSources": []map[string]any{{
				"Size": int64(8_000_000_000),
				"MediaStreams": []map[string]any{
					{"Type": "Video", "Codec": "H264", "Width": 1920, "Height": 1080, "VideoRange": "SDR", "VideoRangeType": "SDR"},
				},
			}},
		},
	}

	var sentInclude string
	mc := &mockClient{getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
		sentInclude = params.Get("IncludeItemTypes")
		var matched []map[string]any
		want := strings.Split(sentInclude, ",")
		for _, it := range episodesAndMovies {
			if slices.Contains(want, jf.GetString(it, "Type")) {
				matched = append(matched, it)
			}
		}
		return jsonInto(map[string]any{"Items": matched, "TotalRecordCount": len(matched)}, dest)
	}}

	// Case-insensitive "series" aggregates Episode sizes by SeriesId.
	seriesOut := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "size_report", "type": "series"}))
	if sentInclude != "Episode" || seriesOut.SizeReportType != "Series" {
		t.Fatalf("sentInclude=%q size_report_type=%q, want Episode and Series", sentInclude, seriesOut.SizeReportType)
	}
	if seriesOut.SizeReport == nil || len(*seriesOut.SizeReport) != 1 || (*seriesOut.SizeReport)[0].SizeMB != 5000 || (*seriesOut.SizeReport)[0].Files != 2 {
		t.Errorf("series size_report = %+v, want 1 series (5000 MB, 2 files)", seriesOut.SizeReport)
	}
	if seriesOut.SizelessSources == nil || *seriesOut.SizelessSources != 1 || !hasNote(seriesOut.Notes, "1 media source had no recorded byte size") {
		t.Errorf("sizeless = %v notes = %v, want 1 sizeless source note", seriesOut.SizelessSources, seriesOut.Notes)
	}

	// Combined "movie, series" ranks movies and series together with per-movie stream and play attributes.
	bothOut := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "size_report", "type": "movie, series"}))
	if bothOut.SizeReportType != "Movie,Series" || bothOut.SizeReport == nil || len(*bothOut.SizeReport) != 2 {
		t.Fatalf("combined size_report = %+v, want Movie,Series with 2 entries", bothOut)
	}
	top := (*bothOut.SizeReport)[0]
	if top.Name != "Copper Tide" || top.VideoCodec != "h264" || top.Resolution != "1920x1080" || top.VideoRange != "SDR" || top.Played == nil || *top.Played || !top.InProgress {
		t.Errorf("top movie entry = %+v, want Copper Tide h264 1920x1080 SDR played=false in_progress=true", top)
	}

	// Empty default Series suggests passing type=Movie.
	mcEmpty := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
	}}
	emptyOut := structured[jf.AnalyticsOutput](t, callTool(t, mcEmpty, "", "jellyfin_analytics", map[string]any{"action": "size_report"}))
	if !hasNote(emptyOut.Notes, "pass type=Movie") {
		t.Errorf("empty default size_report notes = %v, want pass type=Movie hint", emptyOut.Notes)
	}
}

func TestAnalytics_LibrarySize_PagingRuntimeSizelessPartialFailureAndCancel(t *testing.T) {
	// Multi-page Movie scan + sizeless Video source + failed Audio page.
	mc := &mockClient{getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
		switch params.Get("IncludeItemTypes") {
		case "Movie":
			start, _ := strconv.Atoi(params.Get("StartIndex"))
			if start == 0 {
				page1 := make([]map[string]any, jf.DefaultPageSize)
				for i := range page1 {
					page1[i] = map[string]any{
						"Id":           fmt.Sprintf("m-%d", i),
						"RunTimeTicks": int64(3600) * jf.TicksPerSecond, // 1h each
						"MediaSources": []map[string]any{{"Size": int64(10_000_000)}},
					}
				}
				return jsonInto(map[string]any{"Items": page1, "TotalRecordCount": jf.DefaultPageSize + 1}, dest)
			}
			return jsonInto(map[string]any{
				"Items": []map[string]any{{
					"Id":           "m-last",
					"RunTimeTicks": int64(3600) * jf.TicksPerSecond,
					"MediaSources": []map[string]any{{"Size": int64(10_000_000)}, {"Size": int64(0)}},
				}},
				"TotalRecordCount": jf.DefaultPageSize + 1,
			}, dest)
		case "Audio":
			return errors.New("API error 500: disk read failed")
		default:
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		}
	}}

	out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "library_size"}))
	wantFiles := jf.DefaultPageSize + 1
	if out.TotalFiles == nil || *out.TotalFiles != wantFiles {
		t.Errorf("total_files = %v, want %d", out.TotalFiles, wantFiles)
	}
	if out.TotalRuntimeHours == nil || *out.TotalRuntimeHours != float64(wantFiles) {
		t.Errorf("total_runtime_hours = %v, want %v", out.TotalRuntimeHours, float64(wantFiles))
	}
	if out.SizelessSources == nil || *out.SizelessSources != 1 || !hasNote(out.Notes, "1 media source had no recorded byte size") {
		t.Errorf("sizeless_sources = %v notes = %v, want 1", out.SizelessSources, out.Notes)
	}
	if len(out.UnreadTypes) != 1 || !strings.Contains(out.UnreadTypes[0], "Audio") {
		t.Errorf("unread_types = %v, want Audio failure", out.UnreadTypes)
	}

	// Context cancellation returns an error instead of partial success.
	mcCancel := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
		return context.Canceled
	}}
	for _, action := range []string{"library_stats", "library_size"} {
		res := callTool(t, mcCancel, "", "jellyfin_analytics", map[string]any{"action": action})
		if !res.IsError {
			t.Errorf("%s on context.Canceled: expected IsError=true, got %s", action, resultText(t, res))
		}
	}
}

func TestAnalytics_DuplicateCheck_MergedVersionsCopyDetailsAndLimit(t *testing.T) {
	items := []map[string]any{
		{
			"Id": "mv-1", "Name": "Night Ferry", "Type": "Movie", "ProductionYear": 2023,
			"MediaSourceCount": 2,
			"MediaSources": []map[string]any{
				{"Id": "s1", "Name": "2160p", "Container": "mkv", "Path": "/media/movies/Night Ferry - 2160p.mkv", "Size": int64(12_000_000_000), "MediaStreams": []map[string]any{{"Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160}}},
				{"Id": "s2", "Name": "1080p", "Container": "mp4", "Path": "/media/movies/Night Ferry - 1080p.mp4", "Size": int64(4_000_000_000), "MediaStreams": []map[string]any{{"Type": "Video", "Codec": "h264", "Width": 1920, "Height": 1080}}},
			},
		},
		{"Id": "d1-a", "Name": "Harbor Light", "Type": "Movie", "ProductionYear": 2019, "Path": "/media/movies/Harbor1.mkv", "MediaSources": []map[string]any{{"Size": int64(5_000_000_000), "MediaStreams": []map[string]any{{"Type": "Video", "Codec": "hevc", "Width": 1920, "Height": 1080}}}}},
		{"Id": "d1-b", "Name": "Harbor Light", "Type": "Movie", "ProductionYear": 2019, "Path": "/media/movies/Harbor2.mkv", "MediaSources": []map[string]any{{"Size": int64(2_000_000_000), "MediaStreams": []map[string]any{{"Type": "Video", "Codec": "h264", "Width": 1280, "Height": 720}}}}},
		{"Id": "d2-a", "Name": "Winter Quay", "Type": "Movie", "ProductionYear": 2021, "Path": "/media/archive/Winter1.mkv", "MediaSources": []map[string]any{{"Size": int64(3_000_000_000)}}},
		{"Id": "d2-b", "Name": "Winter Quay", "Type": "Movie", "ProductionYear": 2021, "Path": "/media/archive/Winter2.mkv", "MediaSources": []map[string]any{{"Size": int64(3_000_000_000)}}},
	}
	mc := &mockClient{getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		if endpoint == "/Library/VirtualFolders" {
			return jsonInto([]map[string]any{
				{"Name": "Movies", "ItemId": "lib-1", "Locations": []string{"/media/movies"}},
				{"Name": "Archive", "ItemId": "lib-2", "Locations": []string{"/media/archive"}},
			}, dest)
		}
		return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
	}}

	out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "duplicate_check", "limit": 1}))
	if out.TotalGroups == nil || *out.TotalGroups != 2 || out.Duplicates == nil || len(*out.Duplicates) != 1 {
		t.Fatalf("total_groups=%v len(duplicates)=%v, want 2 and 1", out.TotalGroups, out.Duplicates)
	}
	cp := (*out.Duplicates)[0].Copies[0]
	if cp.SizeMB != 5000 || cp.SizeGB != 5.0 || cp.Resolution != "1920x1080" || cp.VideoCodec != "hevc" || cp.LibraryName != "Movies" {
		t.Errorf("copy[0] = %+v, want 5000 MB, 5.0 GB, 1920x1080, hevc, Movies", cp)
	}
	if out.MergedVersionCount == nil || *out.MergedVersionCount != 1 || out.MergedVersions == nil || len(*out.MergedVersions) != 1 {
		t.Fatalf("merged_versions = %+v, want 1 Night Ferry entry", out.MergedVersions)
	}
	mv := (*out.MergedVersions)[0]
	if mv.Name != "Night Ferry" || mv.LibraryName != "Movies" || len(mv.Versions) != 2 || mv.Versions[0].Resolution != "3840x2160" {
		t.Errorf("merged_versions[0] = %+v, want Night Ferry in Movies with 2 versions", mv)
	}
	if !hasNote(out.Notes, "Showing 1 of 2") {
		t.Errorf("notes = %v, want limit truncation note", out.Notes)
	}
}

func TestAnalytics_CodecReport_UnitsAndUnknownParentID(t *testing.T) {
	items := []map[string]any{{
		"Id": "m-1",
		"MediaSources": []map[string]any{{
			"Container": "mkv",
			"MediaStreams": []map[string]any{
				{"Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160, "VideoRangeType": "HDR10", "BitDepth": 10},
				{"Type": "Audio", "Codec": "truehd"},
				{"Type": "Audio", "Codec": "ac3"},
			},
		}},
	}}
	mc := &mockClient{getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/Library/VirtualFolders":
			return jsonInto([]map[string]any{{"Name": "Movies", "ItemId": "11111111111111111111111111111111"}}, dest)
		case "/Items/00000000000000000000000000000099":
			return &jf.APIError{StatusCode: 404, Body: "not found"}
		default:
			return jsonInto(map[string]any{"Items": items, "TotalRecordCount": 1}, dest)
		}
	}}

	out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "codec_report"}))
	if out.CodecReport == nil || out.CodecReport.ItemType != "Movie" || out.CodecReport.TotalItems != 1 || out.CodecReport.TotalMediaSources != 1 || out.CodecReport.TotalVideoStreams != 1 || out.CodecReport.TotalAudioStreams != 2 {
		t.Errorf("codec_report = %+v, want Movie, 1 item, 1 source, 1 video stream, 2 audio streams", out.CodecReport)
	}

	errRes := callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "codec_report", "parent_id": "00000000000000000000000000000099"})
	if !errRes.IsError || !strings.Contains(resultText(t, errRes), "No library or folder with ID '00000000000000000000000000000099'") || !strings.Contains(resultText(t, errRes), "Movies (11111111111111111111111111111111)") {
		t.Errorf("unknown parent_id result = %q, want not-found error with library ID", resultText(t, errRes))
	}
}

func TestAnalytics_NeverPlayedAndRecentlyAdded_UserDateResolutionAndSlimItems(t *testing.T) {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")
	var lastParams url.Values
	mc := &mockClient{getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
		if endpoint == "/Users" {
			return jsonInto([]map[string]any{{"Id": "u-kenji", "Name": "kenji"}}, dest)
		}
		lastParams = params
		return jsonInto(map[string]any{
			"Items": []map[string]any{{
				"Id": "m-1", "Name": "Signal Harbor", "Type": "Movie",
				"Overview":    "Long overview that should be omitted from list rows.",
				"DateCreated": now, "Width": 3840, "Height": 2160,
			}},
			"TotalRecordCount": 1,
		}, dest)
	}}

	np := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "never_played", "user_id": "kenji"}))
	if np.User != "kenji" || np.Items == nil || len(*np.Items) != 1 {
		t.Fatalf("never_played user=%q items=%+v, want user kenji and 1 item", np.User, np.Items)
	}
	if it := (*np.Items)[0]; it.Overview != "" || it.DateAdded == "" || it.Resolution != "3840x2160" {
		t.Errorf("never_played item = %+v, want empty overview, non-empty date_added, and 3840x2160", it)
	}

	ra := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{"action": "recently_added", "days": 7}))
	if lastParams.Get("IsMissing") != "false" || !strings.Contains(lastParams.Get("IncludeItemTypes"), "Movie,Episode") {
		t.Errorf("recently_added params = %v, want IsMissing=false and default leaf IncludeItemTypes", lastParams)
	}
	if ra.WindowStart == "" || ra.Items == nil || len(*ra.Items) != 1 || (*ra.Items)[0].Overview != "" || (*ra.Items)[0].Resolution != "3840x2160" {
		t.Errorf("recently_added = %+v, want window_start, empty overview, and 3840x2160", ra)
	}
}

func TestAnalytics_ScopingFiltersCodecRangeTitleListsAndNumericSizes(t *testing.T) {
	movies := []map[string]any{
		{
			"Id": "m-4k-dv", "Name": "Copper Tide", "Type": "Movie",
			"UserData": map[string]any{"Played": false},
			"MediaSources": []map[string]any{
				{
					"Size": int64(50_000_000_000), "Container": "mkv",
					"MediaStreams": []map[string]any{
						{"Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160, "VideoRange": "HDR", "VideoRangeType": "DOVIWithHDR10", "BitDepth": 10},
						{"Type": "Audio", "Codec": "truehd"},
					},
				},
				{
					"Size": int64(8_000_000_000), "Container": "mp4",
					"MediaStreams": []map[string]any{
						{"Type": "Video", "Codec": "h264", "Width": 1920, "Height": 1080, "VideoRange": "SDR", "VideoRangeType": "SDR", "BitDepth": 8},
					},
				},
			},
		},
		{
			"Id": "m-1080-h264", "Name": "Signal Harbor", "Type": "Movie",
			"UserData": map[string]any{"Played": true},
			"MediaSources": []map[string]any{{
				"Size": int64(15_000_000_000), "Container": "mkv",
				"MediaStreams": []map[string]any{
					{"Type": "Video", "Codec": "H264", "Width": 1920, "Height": 1080, "VideoRange": "SDR", "VideoRangeType": "SDR", "BitDepth": 8},
				},
			}},
		},
		{
			"Id": "m-4k-hdr10", "Name": "Winter Quay", "Type": "Movie",
			"UserData": map[string]any{"Played": false},
			"MediaSources": []map[string]any{{
				"Size": int64(30_000_000_000), "Container": "mkv",
				"MediaStreams": []map[string]any{
					{"Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160, "VideoRange": "HDR", "VideoRangeType": "HDR10", "BitDepth": 10},
				},
			}},
		},
	}

	var gotParams url.Values
	mc := &mockClient{
		serverVersion: "12.4.0",
		getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
			gotParams = maps.Clone(params)
			var filtered []map[string]any
			for _, m := range movies {
				if params.Get("IsPlayed") == "false" && jf.GetBool(jf.ToMap(m["UserData"]), "Played") {
					continue
				}
				if params.Get("Is4K") == "true" {
					// Simulate Jellyfin 12 returning multi-version items twice when Is4K=true matches.
					if jf.GetString(m, "Id") == "m-1080-h264" {
						continue
					}
					filtered = append(filtered, m)
					if jf.GetString(m, "Id") == "m-4k-dv" {
						filtered = append(filtered, m)
					}
					continue
				}
				filtered = append(filtered, m)
			}
			return jsonInto(map[string]any{"Items": filtered, "TotalRecordCount": len(filtered)}, dest)
		},
	}

	// 1. library_size with is_4k=true and /Items scoping params forwards query values,
	// deduplicates Jellyfin 12 multi-version duplicate rows, and counts only the 4K MediaSource.
	size4K := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{
		"action":             "library_size",
		"type":               "Movie",
		"is_4k":              true,
		"min_width":          3800,
		"years":              "2023, 2024",
		"genres":             "Sci-Fi, Drama",
		"is_played":          false,
		"has_subtitles":      true,
		"subtitle_languages": "eng, spa",
	}))
	for k, want := range map[string]string{
		"Is4K":              "true",
		"MinWidth":          "3800",
		"Years":             "2023,2024",
		"Genres":            "Sci-Fi|Drama",
		"IsPlayed":          "false",
		"HasSubtitles":      "true",
		"SubtitleLanguages": "eng,spa",
	} {
		if gotParams.Get(k) != want {
			t.Errorf("library_size param %s = %q, want %q", k, gotParams.Get(k), want)
		}
	}
	if size4K.TotalSizeGB == nil || *size4K.TotalSizeGB != 80.0 || size4K.TotalFiles == nil || *size4K.TotalFiles != 2 {
		t.Errorf("4K library_size = %+v, want 80.0 GB across 2 4K files (excluding 8 GB 1080p secondary source and duplicate row)", size4K)
	}

	// 2. size_report with video_codec='H.264' filters to H.264 sources and ranks by matching source size.
	h264Out := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{
		"action":      "size_report",
		"type":        "Movie",
		"video_codec": "H.264",
	}))
	if h264Out.SizeReport == nil || len(*h264Out.SizeReport) != 2 {
		t.Fatalf("h264 size_report = %+v, want 2 H.264 movies", h264Out.SizeReport)
	}
	if (*h264Out.SizeReport)[0].Name != "Signal Harbor" || (*h264Out.SizeReport)[0].SizeGB != 15.0 || (*h264Out.SizeReport)[1].Name != "Copper Tide" || (*h264Out.SizeReport)[1].SizeGB != 8.0 {
		t.Errorf("h264 size_report rows = %+v, want Signal Harbor (15.0 GB) then Copper Tide (8.0 GB H.264 version)", h264Out.SizeReport)
	}

	// 3. codec_report with video_range='HDR' lists both Dolby Vision and HDR10 titles in size_report.
	hdrCodecOut := structured[jf.AnalyticsOutput](t, callTool(t, mc, "", "jellyfin_analytics", map[string]any{
		"action":      "codec_report",
		"type":        "Movie",
		"video_range": "HDR",
	}))
	if hdrCodecOut.SizeReport == nil || len(*hdrCodecOut.SizeReport) != 2 || hdrCodecOut.TotalCount == nil || *hdrCodecOut.TotalCount != 2 {
		t.Fatalf("HDR codec_report titles = %+v (total=%v), want 2 matching HDR/DV titles", hdrCodecOut.SizeReport, hdrCodecOut.TotalCount)
	}
	if (*hdrCodecOut.SizeReport)[0].VideoRange != "DOVIWithHDR10" || (*hdrCodecOut.SizeReport)[1].VideoRange != "HDR10" {
		t.Errorf("HDR codec_report rows = %+v, want DOVIWithHDR10 and HDR10", hdrCodecOut.SizeReport)
	}

	// 4. Validation rejects invalid filter combinations cleanly without network calls.
	for _, bad := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "library_size", "is_4k": false}, "is_4k=false matches nothing"},
		{map[string]any{"action": "never_played", "is_played": true}, "cannot be combined with never_played"},
		{map[string]any{"action": "library_stats", "video_codec": "hevc"}, "only supported for library_size, size_report, and codec_report"},
		{map[string]any{"action": "library_size", "years": "nineties"}, "4-digit production years"},
		{map[string]any{"action": "library_size", "has_subtitles": false, "subtitle_languages": "eng"}, "cannot be combined with has_subtitles=false"},
	} {
		res := callTool(t, mc, "", "jellyfin_analytics", bad.args)
		if !res.IsError || !strings.Contains(resultText(t, res), bad.want) {
			t.Errorf("args=%v: got isError=%v %q, want %q", bad.args, res.IsError, resultText(t, res), bad.want)
		}
	}
}
