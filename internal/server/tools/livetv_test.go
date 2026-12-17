package tools_test

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

// liveTVGetCall records one Get request.
type liveTVGetCall struct {
	endpoint string
	params   url.Values
}

// liveTVTimerDefaults is a SeriesTimerInfoDto as GET /LiveTv/Timers/Defaults
// returns it for a program.
var liveTVTimerDefaults = map[string]any{
	"ProgramId":         "program-1",
	"ExternalProgramId": "external-program-1",
	"ChannelId":         "channel-1",
	"ChannelName":       "Channel A",
	"Name":              "Test Show",
	"RecordAnyTime":     true,
	"RecordAnyChannel":  false,
	"RecordNewOnly":     true,
	"Days":              []any{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
	"DayPattern":        "Daily",
	"PrePaddingSeconds": float64(60),
}

func TestRecordings_CreateSeriesTimer_PostsTimerDefaults(t *testing.T) {
	var gets []liveTVGetCall
	var posts []postCall
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gets = append(gets, liveTVGetCall{endpoint: endpoint, params: maps.Clone(params)})
			return jsonInto(liveTVTimerDefaults, dest)
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, reqBody any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: maps.Clone(params), body: reqBody})
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{
		"action":     "create_series_timer",
		"program_id": "program-1",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if len(gets) != 2 {
		t.Fatalf("got %d GET requests, want 2 (Timers/Defaults + SeriesTimers readback)", len(gets))
	}
	if gets[0].endpoint != "/LiveTv/Timers/Defaults" {
		t.Errorf("defaults endpoint = %q, want /LiveTv/Timers/Defaults", gets[0].endpoint)
	}
	if gets[1].endpoint != "/LiveTv/SeriesTimers" {
		t.Errorf("readback endpoint = %q, want /LiveTv/SeriesTimers", gets[1].endpoint)
	}
	if want := (url.Values{"programId": {"program-1"}}); !reflect.DeepEqual(gets[0].params, want) {
		t.Errorf("defaults params = %v, want %v", gets[0].params, want)
	}
	if len(posts) != 1 {
		t.Fatalf("got %d POST requests, want 1", len(posts))
	}
	if posts[0].endpoint != "/LiveTv/SeriesTimers" {
		t.Errorf("create endpoint = %q, want /LiveTv/SeriesTimers", posts[0].endpoint)
	}
	if len(posts[0].params) != 0 {
		t.Errorf("create params = %v, want none", posts[0].params)
	}
	if got, want := bodyShape(t, posts[0].body), bodyShape(t, liveTVTimerDefaults); !reflect.DeepEqual(got, want) {
		t.Errorf("create body = %v, want the defaults unchanged: %v", got, want)
	}
}

func TestRecordings_CreateSeriesTimer_DefaultsErrorStopsCreation(t *testing.T) {
	var posts []postCall
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			return errors.New("API error 404: program not found")
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, reqBody any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: params, body: reqBody})
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{
		"action":     "create_series_timer",
		"program_id": "program-1",
	})

	text := resultText(t, result)
	if !result.IsError {
		t.Fatalf("expected an error when defaults cannot be fetched, got: %s", text)
	}
	if !strings.Contains(text, "program not found") {
		t.Errorf("expected the server error in the result, got: %s", text)
	}
	if len(posts) != 0 {
		t.Errorf("got %d POST requests, want none: %+v", len(posts), posts)
	}
}

func TestLiveTV_Tuners_ListsConfiguredTunerHosts(t *testing.T) {
	var gets []liveTVGetCall
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gets = append(gets, liveTVGetCall{endpoint: endpoint, params: maps.Clone(params)})
			return jsonInto(map[string]any{
				"TunerHosts": []map[string]any{
					{"Id": "tuner-1", "Type": "hdhomerun", "FriendlyName": "Tuner A", "Url": "http://tuner-a.example", "TunerCount": 2},
					{"Id": "tuner-2", "Type": "m3u", "FriendlyName": "Tuner B", "Url": "/data/tuner-b.m3u", "TunerCount": 1},
				},
				"ListingProviders": []map[string]any{
					{"Id": "provider-1", "Type": "schedulesdirect", "Password": "placeholder-password"},
				},
				"RecordingPath": "/data/recordings",
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{
		"action": "tuners",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if len(gets) != 1 {
		t.Fatalf("got %d GET requests, want 1", len(gets))
	}
	if gets[0].endpoint != "/System/Configuration/livetv" {
		t.Errorf("endpoint = %q, want /System/Configuration/livetv", gets[0].endpoint)
	}
	if len(gets[0].params) != 0 {
		t.Errorf("params = %v, want none", gets[0].params)
	}
	for _, want := range []string{"Configured tuner hosts (2)", "Tuner A", "tuner-2", `"/data/recordings"`, `"(redacted)"`} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in result, got: %s", want, text)
		}
	}
	if strings.Contains(text, "placeholder-password") {
		t.Errorf("result leaked placeholder-password: %s", text)
	}
}

func TestLiveTV_Tuners_NoneConfigured(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{"TunerHosts": []any{}}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{
		"action": "tuners",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if !strings.Contains(text, "No tuner hosts are configured") {
		t.Errorf("expected the empty-configuration message, got: %s", text)
	}
}

func TestLiveTV_Tuners_RedactsURLCredentials(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{"TunerHosts": []map[string]any{
				{"Id": "tuner-1", "Type": "m3u", "Url": "http://account:secret-a@iptv.example.com/get.php?username=account&password=secret-b"},
				{"Id": "tuner-2", "Type": "hdhomerun", "Url": "http://tuner-b.example.com:5004"},
				{"Id": "tuner-3", "Type": "m3u", "Url": "/data/tuner-c.m3u"},
				{"Id": "tuner-4", "Type": "m3u", "Url": "http://xtream.example.com/live/account/secret-c/playlist.m3u"},
				{"Id": "tuner-5", "Type": "m3u", "Url": "http://account:secret-d%zz@broken.example.com/"},
			}}, dest)
		},
	}

	text := resultText(t, callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "tuners"}))
	for _, secret := range []string{"secret-a", "secret-b", "secret-c", "secret-d", "account"} {
		if strings.Contains(text, secret) {
			t.Errorf("result leaks %q: %s", secret, text)
		}
	}
	for _, want := range []string{
		`"http://iptv.example.com (path, credentials, and query removed)"`,
		`"http://tuner-b.example.com:5004"`,
		`"/data/tuner-c.m3u"`,
		`"http://xtream.example.com (path, credentials, and query removed)"`,
		`"(URL withheld: it could not be parsed for redaction)"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in result, got: %s", want, text)
		}
	}
}

// Program listings give each program's channel and its start and end in the
// server's time zone, and timers state their times in that zone as well.
func TestLiveTV_ProgramAndTimerTimesInServerZone(t *testing.T) {
	loc := time.FixedZone("UTC-5", -5*60*60)
	inZone(t, loc)
	mc := &mockClient{getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/LiveTv/Programs":
			return jsonInto(map[string]any{"TotalRecordCount": 1, "Items": []map[string]any{{
				"Id": "p1", "Name": "Evening News", "Type": "Program", "ChannelName": "Channel 4",
				"StartDate": "2026-01-02T23:00:00.0000000Z", "EndDate": "2026-01-02T23:30:00.0000000Z",
			}}}, dest)
		case "/LiveTv/Timers":
			return jsonInto(map[string]any{"Items": []map[string]any{{
				"Id": "t1", "Name": "Evening News", "StartDate": "2026-01-02T23:00:00.0000000Z", "EndDate": "2026-01-02T23:30:00.0000000Z",
			}}}, dest)
		}
		return nil
	}}
	programs := resultText(t, callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "programs"}))
	for _, want := range []string{`"start_time":"2026-01-02T18:00:00-05:00"`, `"end_time":"2026-01-02T18:30:00-05:00"`, `"channel_name":"Channel 4"`} {
		if !strings.Contains(programs, want) {
			t.Errorf("programs missing %s:\n%s", want, programs)
		}
	}
	timers := resultText(t, callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "timers"}))
	if !strings.Contains(timers, `"start_date":"2026-01-02T18:00:00-05:00"`) || strings.Contains(timers, "23:00:00") {
		t.Errorf("timers not in the server zone:\n%s", timers)
	}
}

func TestRecordings_DestructivePromptsIdentifyTarget(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/LiveTv/Recordings/rec-1":
				return jsonInto(map[string]any{"Name": "Evening Talk", "EpisodeTitle": "Pilot"}, dest)
			case "/LiveTv/Timers/timer-1":
				return jsonInto(map[string]any{"Name": "Morning News", "ChannelName": "Channel 7"}, dest)
			case "/LiveTv/SeriesTimers/st-1":
				return jsonInto(map[string]any{"Name": "Quiz Show", "ChannelName": "Channel 4"}, dest)
			}
			return nil
		},
	}

	delRes := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "delete_recording", "recording_id": "rec-1"})
	if text := resultText(t, delRes); !strings.Contains(text, "Delete recording 'Evening Talk - Pilot' permanently?") {
		t.Errorf("delete prompt = %s", text)
	}

	timerRes := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "cancel_timer", "timer_id": "timer-1"})
	if text := resultText(t, timerRes); !strings.Contains(text, "Cancel scheduled recording timer 'Morning News' (Channel 7)?") {
		t.Errorf("cancel_timer prompt = %s", text)
	}

	seriesRes := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "cancel_series_timer", "timer_id": "st-1"})
	if text := resultText(t, seriesRes); !strings.Contains(text, "Cancel series recording rule 'Quiz Show' (Channel 4)?") {
		t.Errorf("cancel_series_timer prompt = %s", text)
	}
}

func TestLiveTV_AllActionsFiltersTimersDeletesAndRedaction(t *testing.T) {
	loc := time.FixedZone("UTC-5", -5*60*60)
	inZone(t, loc)

	const (
		viewerID = "11111111111111111111111111111111"
		ch7ID    = "77777777777777777777777777777777"
		ch9ID    = "99999999999999999999999999999999"
		progID   = "pppp1111pppp1111pppp1111pppp1111"
		recID    = "rrrr1111rrrr1111rrrr1111rrrr1111"
		timerID  = "tttt1111tttt1111tttt1111tttt1111"
		stID     = "ssss1111ssss1111ssss1111ssss1111"
	)

	var posts []postCall
	var dels []string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": viewerID, "Name": "viewer"}}, dest)
			case "/LiveTv/Info":
				return jsonInto(map[string]any{
					"IsEnabled":    true,
					"EnabledUsers": []string{viewerID},
					"Services":     []map[string]any{{"Name": "Emby", "Status": "Ok"}},
				}, dest)
			case "/LiveTv/GuideInfo":
				return jsonInto(map[string]any{
					"StartDate": "2026-12-15T00:00:00Z",
					"EndDate":   "2026-12-22T00:00:00Z",
				}, dest)
			case "/System/Configuration/livetv":
				return jsonInto(map[string]any{
					"TunerHosts": []map[string]any{
						{"Id": "th-1", "Type": "m3u", "Url": "//iptv.example.com/live/user/secret-tok/lineup.m3u"},
					},
					"ListingProviders": []map[string]any{
						{"Id": "lp-1", "Type": "xmltv", "Path": "https://epg.example.com/feed.xml?api_key=epg-secret", "Username": "epg-user", "Password": "epg-password"},
					},
					"PrePaddingSeconds":  60,
					"PostPaddingSeconds": 180,
					"GuideDays":          7,
				}, dest)
			case "/LiveTv/Channels":
				return jsonInto(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{"Id": ch7ID, "Name": "Harbor News 7", "Number": "7.1", "ChannelType": "TV", "UserData": map[string]any{"IsFavorite": true}, "CurrentProgram": map[string]any{"Id": progID, "Name": "Evening Report"}},
						{"Id": ch9ID, "Name": "Harbor Arena 9", "Number": "9.1", "ChannelType": "TV", "UserData": map[string]any{"IsFavorite": false}},
					},
				}, dest)
			case "/LiveTv/Channels/" + ch7ID:
				return jsonInto(map[string]any{
					"Id": ch7ID, "Name": "Harbor News 7", "Number": "7.1", "ChannelType": "TV",
					"CurrentProgram": map[string]any{"Id": progID, "Name": "Evening Report"},
					"MediaStreams":   []map[string]any{{"Type": "Video", "Codec": "h264", "Width": 1920, "Height": 1080}},
				}, dest)
			case "/LiveTv/Programs":
				return jsonInto(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{"Id": progID, "Name": "Harbor Quiz", "EpisodeTitle": "Contest 101", "ChannelId": ch7ID, "ChannelName": "Harbor News 7", "IsSeries": true, "IsRepeat": false, "StartDate": "2026-12-16T00:00:00Z", "EndDate": "2026-12-16T00:30:00Z"},
						{"Id": "p-2", "Name": "Harbor Lights", "ChannelId": ch9ID, "ChannelName": "Harbor Arena 9", "IsMovie": true, "IsRepeat": true, "StartDate": "2026-12-16T01:00:00Z", "EndDate": "2026-12-16T03:00:00Z"},
					},
				}, dest)
			case "/LiveTv/Programs/" + progID:
				return jsonInto(map[string]any{
					"Id": progID, "Name": "Harbor Quiz", "EpisodeTitle": "Contest 101", "ProductionYear": 2024, "IsRepeat": false,
					"People":       []map[string]any{{"Name": "Elena Vance", "Type": "Actor", "Role": "Host"}},
					"ExternalUrls": []map[string]any{{"Name": "ExampleDB", "Url": "https://db.example.com/101"}},
				}, dest)
			case "/LiveTv/Programs/Recommended":
				return jsonInto(map[string]any{
					"TotalRecordCount": 30,
					"Items": []map[string]any{
						{"Id": progID, "Name": "Harbor Quiz", "ChannelId": ch7ID, "ChannelName": "Harbor News 7"},
					},
				}, dest)
			case "/LiveTv/Recordings":
				return jsonInto(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{"Id": recID, "Name": "Bulletin 1", "SeriesName": "Harbor News Desk", "Genres": []string{"News"}, "Path": "/rec/news.ts", "UserData": map[string]any{"Played": true}, "MediaSources": []map[string]any{{"Size": 8_000_000, "Container": "ts", "MediaStreams": []map[string]any{{"Type": "Video", "Codec": "h264"}, {"Type": "Audio", "Codec": "aac"}}}}},
						{"Id": "rec-movie", "Name": "Glass Meridian", "Type": "Movie", "Genres": []string{"Movie"}, "Path": "/rec/movie.ts", "UserData": map[string]any{"Played": false}},
					},
				}, dest)
			case "/LiveTv/Recordings/" + recID:
				return jsonInto(map[string]any{
					"Id": recID, "Name": "Bulletin 1", "SeriesName": "Harbor News Desk", "ChannelName": "Harbor News 7", "Status": "InProgress",
					"MediaSources": []map[string]any{{"Size": 8_000_000, "Container": "ts", "MediaStreams": []map[string]any{{"Type": "Video", "Codec": "h264"}, {"Type": "Audio", "Codec": "aac"}}}},
				}, dest)
			case "/LiveTv/Recordings/Folders":
				if params.Get("userId") == "" {
					t.Errorf("expected userId on /LiveTv/Recordings/Folders")
				}
				return jsonInto(map[string]any{"TotalRecordCount": 1, "Items": []map[string]any{{"Id": "f-1", "Name": "Recordings", "Type": "CollectionFolder"}}}, dest)
			case "/LiveTv/Timers":
				return jsonInto(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{"Id": timerID, "Name": "Harbor Quiz", "ChannelId": ch7ID, "ChannelName": "Harbor News 7", "SeriesTimerId": stID, "Status": "InProgress", "StartDate": "2026-12-16T00:00:00Z", "EndDate": "2026-12-16T00:30:00Z", "ProgramInfo": map[string]any{"Overview": strings.Repeat("bloat ", 500)}},
						{"Id": "t-2", "Name": "Harbor Quiz", "ChannelId": ch7ID, "ChannelName": "Harbor News 7", "SeriesTimerId": stID, "Status": "New", "StartDate": "2026-12-17T00:00:00Z", "EndDate": "2026-12-17T00:30:00Z"},
					},
				}, dest)
			case "/LiveTv/Timers/" + timerID:
				return jsonInto(map[string]any{"Id": timerID, "Name": "Harbor Quiz", "ChannelId": ch7ID, "ChannelName": "Harbor News 7", "Status": "InProgress", "Priority": 0, "StartDate": "2026-12-16T00:00:00Z", "EndDate": "2026-12-16T00:30:00Z"}, dest)
			case "/LiveTv/Timers/Defaults":
				return jsonInto(maps.Clone(liveTVTimerDefaults), dest)
			case "/LiveTv/SeriesTimers":
				return jsonInto(map[string]any{
					"TotalRecordCount": 2,
					"Items": []map[string]any{
						{"Id": stID, "Name": "Harbor Quiz", "Priority": 1, "RecordNewOnly": false, "DateCreated": "2026-12-15T12:00:00Z"},
						{"Id": "st-2", "Name": "Harbor Late Show", "Priority": 5, "RecordNewOnly": true, "DateCreated": "2026-12-15T12:00:00Z"},
					},
				}, dest)
			case "/LiveTv/SeriesTimers/" + stID:
				return jsonInto(map[string]any{"Id": stID, "Name": "Harbor Quiz", "ChannelId": ch7ID, "ChannelName": "Harbor News 7", "Priority": 1, "RecordNewOnly": false}, dest)
			default:
				return errors.New("API error 404: not found")
			}
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: maps.Clone(params), body: body})
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			dels = append(dels, endpoint)
			return nil
		},
	}

	// tuners redacts scheme-relative tuner URLs and XMLTV Path URLs + provider credentials.
	tunersText := resultText(t, callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "tuners"}))
	for _, secret := range []string{"secret-tok", "epg-secret", "epg-user", "epg-password"} {
		if strings.Contains(tunersText, secret) {
			t.Errorf("tuners leaked %q: %s", secret, tunersText)
		}
	}
	if !strings.Contains(tunersText, `"pre_padding_seconds":60`) || !strings.Contains(tunersText, `"post_padding_seconds":180`) {
		t.Errorf("tuners missing DVR padding settings: %s", tunersText)
	}

	// info, guide_info, channel (by number "7.1"), program, recording, recording_folders, timer, series_timer.
	if res := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "info"}); res.IsError || !strings.Contains(resultText(t, res), `"is_enabled":true`) {
		t.Errorf("info failed: %s", resultText(t, res))
	}
	if res := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "guide_info"}); res.IsError || !strings.Contains(resultText(t, res), "2026-12-14T19:00:00-05:00") {
		t.Errorf("guide_info failed: %s", resultText(t, res))
	}
	chRes := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "channel", "channel_id": "7.1", "user_id": "viewer"})
	if chRes.IsError || !strings.Contains(resultText(t, chRes), `"number":"7.1"`) || !strings.Contains(resultText(t, chRes), `"1920x1080"`) {
		t.Errorf("channel by number 7.1 failed: %s", resultText(t, chRes))
	}
	chsRes := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "channels", "user_id": "viewer", "is_favorite": true})
	if chsRes.IsError || !strings.Contains(resultText(t, chsRes), `"Harbor News 7"`) || strings.Contains(resultText(t, chsRes), `"Harbor Arena 9"`) {
		t.Errorf("channels is_favorite filter failed: %s", resultText(t, chsRes))
	}
	pSearch := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "programs", "channel_ids": []any{"7.1", "9.1"}, "query": "Harbor Quiz"})
	if pSearch.IsError || !strings.Contains(resultText(t, pSearch), `"Contest 101"`) || strings.Contains(resultText(t, pSearch), `"Harbor Lights"`) {
		t.Errorf("programs query filter failed: %s", resultText(t, pSearch))
	}
	pDetail := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "program", "program_id": progID})
	if pDetail.IsError || !strings.Contains(resultText(t, pDetail), `"Elena Vance"`) || !strings.Contains(resultText(t, pDetail), `"https://db.example.com/101"`) {
		t.Errorf("program detail failed: %s", resultText(t, pDetail))
	}
	recPage := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "recommended", "user_id": "viewer", "start_index": 25, "limit": 5})
	if recPage.IsError || !strings.Contains(resultText(t, recPage), "start_index=25") {
		t.Errorf("recommended paging failed: %s", resultText(t, recPage))
	}

	// recordings filters is_news client-side when Jellyfin returns non-news recordings, and recording_folders + recording work.
	newsRecs := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "recordings", "is_news": true})
	if newsRecs.IsError || !strings.Contains(resultText(t, newsRecs), `"Bulletin 1"`) || strings.Contains(resultText(t, newsRecs), `"Glass Meridian"`) {
		t.Errorf("recordings is_news filter failed: %s", resultText(t, newsRecs))
	}
	if res := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "recording_folders"}); res.IsError || !strings.Contains(resultText(t, res), `"Recordings"`) {
		t.Errorf("recording_folders failed: %s", resultText(t, res))
	}
	if res := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "recording", "recording_id": recID}); res.IsError || !strings.Contains(resultText(t, res), `"h264"`) {
		t.Errorf("recording detail failed: %s", resultText(t, res))
	}

	// timers strips ProgramInfo bloat; timer & series_timer work; series_timers sorts by Priority Descending and localizes DateCreated.
	timersText := resultText(t, callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "timers"}))
	if strings.Contains(timersText, "bloat") {
		t.Errorf("timers leaked raw ProgramInfo bloat")
	}
	if res := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "timer", "timer_id": timerID}); res.IsError {
		t.Errorf("timer detail failed: %s", resultText(t, res))
	}
	if res := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "series_timer", "timer_id": stID}); res.IsError {
		t.Errorf("series_timer detail failed: %s", resultText(t, res))
	}
	stSorted := resultText(t, callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "series_timers", "sort_by": "Priority", "sort_order": "Descending"}))
	if strings.Index(stSorted, "Harbor Late Show") > strings.Index(stSorted, "Harbor Quiz") || !strings.Contains(stSorted, "2026-12-15T07:00:00-05:00") {
		t.Errorf("series_timers sort or DateCreated localization failed: %s", stSorted)
	}

	// manual create_timer with channel number + post_padding_seconds, update_timer, and update_series_timer.
	manRes := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{
		"action":               "create_timer",
		"channel_id":           "9.1",
		"name":                 "Arena Manual",
		"start_date":           "2026-12-16 19:00",
		"end_date":             "2026-12-16 20:00",
		"post_padding_seconds": 1800,
	})
	if manRes.IsError || len(posts) != 1 {
		t.Fatalf("manual create_timer failed: %s (posts=%d)", resultText(t, manRes), len(posts))
	}
	mBody := posts[0].body.(map[string]any)
	if mBody["ChannelId"] != ch9ID || mBody["PostPaddingSeconds"] != 1800 || mBody["IsPostPaddingRequired"] != true {
		t.Errorf("unexpected manual create_timer body: %#v", mBody)
	}
	posts = nil

	upGate := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{
		"action": "update_series_timer", "timer_id": stID, "record_new_only": true, "priority": 10,
	})
	if upGate.IsError || !strings.Contains(resultText(t, upGate), "CONFIRMATION REQUIRED") {
		t.Fatalf("expected update_series_timer confirmation prompt, got: %s", resultText(t, upGate))
	}
	upApply := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{
		"action": "update_series_timer", "series_timer_id": stID, "options": map[string]any{"record_new_only": true, "priority": 10}, "confirm": true,
	})
	if upApply.IsError || len(posts) != 1 || posts[0].endpoint != "/LiveTv/SeriesTimers/"+stID || !strings.Contains(resultText(t, upApply), `"priority":10`) {
		t.Fatalf("update_series_timer apply failed: %s (posts=%+v)", resultText(t, upApply), posts)
	}
	posts = nil

	upTApply := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{
		"action": "update_timer", "timer_id": timerID, "priority": 4, "confirm": true,
	})
	if upTApply.IsError || len(posts) != 1 || posts[0].endpoint != "/LiveTv/Timers/"+timerID {
		t.Fatalf("update_timer apply failed: %s (posts=%+v)", resultText(t, upTApply), posts)
	}
	posts = nil

	// pre-gate GET 404 returns isError, InProgress warnings appear on delete_recording/cancel_timer/cancel_series_timer, and confirm=true executes DELETE.
	for _, bad := range []map[string]any{
		{"action": "delete_recording", "recording_id": "missing-id"},
		{"action": "cancel_timer", "timer_id": "missing-id"},
		{"action": "cancel_series_timer", "timer_id": "missing-id"},
	} {
		res := callTool(t, mc, "", "jellyfin_live_tv", bad)
		if !res.IsError || strings.Contains(resultText(t, res), "CONFIRMATION REQUIRED") {
			t.Errorf("expected pre-gate error for %v, got: %s", bad, resultText(t, res))
		}
	}
	delGate := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "delete_recording", "recording_id": recID})
	if !strings.Contains(resultText(t, delGate), "InProgress") {
		t.Errorf("expected InProgress cutoff warning on delete_recording: %s", resultText(t, delGate))
	}
	ctGate := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "cancel_timer", "timer_id": timerID})
	if !strings.Contains(resultText(t, ctGate), "InProgress") {
		t.Errorf("expected InProgress cutoff warning on cancel_timer: %s", resultText(t, ctGate))
	}
	cstGate := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "cancel_series_timer", "timer_id": stID})
	if !strings.Contains(resultText(t, cstGate), "InProgress") || !strings.Contains(resultText(t, cstGate), "completed recordings stay on disk") {
		t.Errorf("expected active/pending counts and disk retention on cancel_series_timer: %s", resultText(t, cstGate))
	}
	for _, okDel := range []map[string]any{
		{"action": "delete_recording", "recording_id": recID, "confirm": true},
		{"action": "cancel_timer", "timer_id": timerID, "confirm": true},
		{"action": "cancel_series_timer", "timer_id": stID, "confirm": true},
	} {
		if res := callTool(t, mc, "", "jellyfin_live_tv", okDel); res.IsError {
			t.Errorf("confirmed delete failed for %v: %s", okDel, resultText(t, res))
		}
	}
	if len(dels) != 3 {
		t.Errorf("expected 3 DELETE calls, got %d: %v", len(dels), dels)
	}

	// stray cross-action params and limit < 0 fail validation.
	if res := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "guide_info", "channel_id": "7.1"}); !res.IsError {
		t.Errorf("expected stray channel_id rejection on guide_info")
	}
	if res := callTool(t, mc, "", "jellyfin_live_tv", map[string]any{"action": "channels", "limit": -5}); !res.IsError {
		t.Errorf("expected negative limit rejection on channels")
	}
}
