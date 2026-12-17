package tools_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func TestSessions_List(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Sessions" {
				// The idle session comes first from the server; the
				// result lists the playing one first.
				return jsonInto([]map[string]any{
					{
						"Id":         "session-2",
						"DeviceName": "iPhone",
						"Client":     "Jellyfin Mobile",
						"UserName":   "testuser",
					},
					{
						"Id":         "session-1",
						"DeviceName": "Living Room TV",
						"Client":     "Jellyfin Web",
						"UserName":   "testuser",
						"NowPlayingItem": map[string]any{
							"Name": "Neon Cascade",
							"Type": "Movie",
						},
						"PlayState": map[string]any{
							"IsPaused":   false,
							"PlayMethod": "Transcode",
						},
						"TranscodingInfo": map[string]any{
							"VideoCodec":       "hevc",
							"AudioCodec":       "aac",
							"Container":        "mp4",
							"Bitrate":          float64(1500000),
							"IsVideoDirect":    false,
							"IsAudioDirect":    true,
							"TranscodeReasons": []any{"VideoCodecNotSupported"},
						},
					},
				}, dest)
			}
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action": "list",
	})

	out := structured[jf.SessionsOutput](t, result)
	if out.Sessions == nil || len(*out.Sessions) != 2 {
		t.Fatalf("sessions = %+v, want two", out.Sessions)
	}
	if out.Resume != nil {
		t.Errorf("resume = %+v, want absent for action list", out.Resume)
	}
	playing, idle := (*out.Sessions)[0], (*out.Sessions)[1]
	if playing.SessionID != "session-1" || playing.Status != "playing" || playing.NowPlaying == nil || playing.NowPlaying.Name != "Neon Cascade" {
		t.Errorf("sessions[0] = %+v, want session-1 playing Neon Cascade", playing)
	}
	if playing.PlayState == nil || playing.PlayState.PlayMethod != "Transcode" {
		t.Errorf("sessions[0].play_state = %+v, want play_method Transcode", playing.PlayState)
	}
	if ti := playing.TranscodingInfo; ti == nil || ti.VideoCodec != "hevc" || ti.AudioCodec != "aac" || ti.Container != "mp4" || ti.BitrateKbps != 1500 || ti.IsVideoDirect || !ti.IsAudioDirect || len(ti.TranscodeReasons) != 1 || ti.TranscodeReasons[0] != "VideoCodecNotSupported" {
		t.Errorf("sessions[0].transcoding_info = %+v, want hevc/aac/mp4 at 1500 kbps with VideoCodecNotSupported", ti)
	}
	if idle.SessionID != "session-2" || idle.Status != "connected" || idle.NowPlaying != nil || idle.PlayState != nil || idle.TranscodingInfo != nil {
		t.Errorf("sessions[1] = %+v, want session-2 connected with nothing playing", idle)
	}
}

func TestSessions_List_EpisodePausedAndIdlePlayState(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Sessions" {
				return jsonInto([]map[string]any{
					{
						"Id":         "sess-idle",
						"DeviceName": "Bedroom Phone",
						"Client":     "Jellyfin iOS",
						"UserName":   "alice",
						"PlayState": map[string]any{
							"IsPaused":   false,
							"IsMuted":    false,
							"CanSeek":    false,
							"RepeatMode": "RepeatNone",
						},
					},
					{
						"Id":         "sess-paused",
						"DeviceName": "Den TV",
						"Client":     "Android TV",
						"UserName":   "bob",
						"NowPlayingItem": map[string]any{
							"Id":                "ep-7",
							"Name":              "Frost Quay",
							"Type":              "Episode",
							"SeriesName":        "Beacon Point",
							"ParentIndexNumber": 3,
							"IndexNumber":       7,
							"ProductionYear":    2025,
							"RunTimeTicks":      int64(42 * jf.TicksPerMinute),
						},
						"PlayState": map[string]any{
							"IsPaused":            true,
							"IsMuted":             true,
							"CanSeek":             true,
							"PlayMethod":          "DirectPlay",
							"VolumeLevel":         0,
							"AudioStreamIndex":    1,
							"SubtitleStreamIndex": 2,
							"RepeatMode":          "RepeatAll",
						},
					},
					{
						"Id":         "sess-playing",
						"DeviceName": "Kitchen Speaker",
						"Client":     "Finamp",
						"UserName":   "carol",
						"NowPlayingItem": map[string]any{
							"Id":           "tr-1",
							"Name":         "Morning Drift",
							"Type":         "Audio",
							"Artists":      []string{"Harbor Glass"},
							"Album":        "Low Tide",
							"IndexNumber":  2,
							"RunTimeTicks": int64(215 * jf.TicksPerSecond),
						},
						"PlayState": map[string]any{
							"IsPaused":    false,
							"IsMuted":     false,
							"CanSeek":     true,
							"PlayMethod":  "DirectPlay",
							"VolumeLevel": 60,
						},
					},
				}, dest)
			}
			return nil
		},
	}

	out := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{"action": "list"}))
	if out.Sessions == nil || len(*out.Sessions) != 3 {
		t.Fatalf("sessions = %+v, want 3", out.Sessions)
	}
	playing, paused, idle := (*out.Sessions)[0], (*out.Sessions)[1], (*out.Sessions)[2]
	if playing.SessionID != "sess-playing" || playing.Status != "playing" || playing.NowPlaying == nil || playing.NowPlaying.Duration != "3:35" || playing.NowPlaying.Album != "Low Tide" || len(playing.NowPlaying.Artists) != 1 || playing.NowPlaying.Artists[0] != "Harbor Glass" {
		t.Errorf("playing = %+v, want audio session first with duration 3:35 and artist/album", playing)
	}
	if paused.SessionID != "sess-paused" || paused.Status != "paused" || paused.NowPlaying == nil || paused.NowPlaying.SeriesName != "Beacon Point" || paused.NowPlaying.ParentIndexNumber != 3 || paused.NowPlaying.IndexNumber != 7 || paused.NowPlaying.Year != 2025 {
		t.Errorf("paused = %+v, want paused episode with series/season/episode/year", paused)
	}
	if paused.PlayState == nil || !paused.PlayState.IsPaused || !paused.PlayState.IsMuted || !paused.PlayState.CanSeek || paused.PlayState.Volume == nil || *paused.PlayState.Volume != 0 || paused.PlayState.AudioStreamIndex == nil || *paused.PlayState.AudioStreamIndex != 1 || paused.PlayState.SubtitleStreamIndex == nil || *paused.PlayState.SubtitleStreamIndex != 2 || paused.PlayState.RepeatMode != "RepeatAll" {
		t.Errorf("paused.play_state = %+v, want muted paused state with volume 0 and streams 1/2", paused.PlayState)
	}
	if idle.SessionID != "sess-idle" || idle.Status != "connected" || idle.NowPlaying != nil || idle.PlayState == nil || idle.PlayState.IsMuted || idle.PlayState.Volume != nil || idle.PlayState.RepeatMode != "RepeatNone" {
		t.Errorf("idle = %+v, want connected idle session with play_state and nil volume", idle)
	}
	if len(out.Notes) != 1 || out.Notes[0] != "Session summary: 1 playing, 1 paused, 1 connected and idle." {
		t.Errorf("notes = %q, want playing/paused/idle summary", out.Notes)
	}

	idleOnlyOut := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{"action": "list", "user_id": "alice"}))
	if len(idleOnlyOut.Notes) != 1 || idleOnlyOut.Notes[0] != "No sessions are playing media right now (1 connected and idle)." {
		t.Errorf("idle-only notes = %q, want no-playing summary", idleOnlyOut.Notes)
	}
}

func TestSessions_Resume(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gotEndpoint, gotParams = endpoint, params
			return jsonInto(map[string]any{
				"Items": []map[string]any{
					{
						"Id":   "item-1",
						"Name": "Movie in Progress",
						"Type": "Movie",
						"UserData": map[string]any{
							"PlayedPercentage": 45.0,
							"LastPlayedDate":   "2026-11-15T03:29:24.8049239Z",
						},
					},
				},
				"TotalRecordCount": 1,
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action": "resume",
	})

	out := structured[jf.SessionsOutput](t, result)
	if out.Resume == nil || len(*out.Resume) != 1 || (*out.Resume)[0].Progress != "45%" {
		t.Errorf("resume = %+v, want one item at 45%%", out.Resume)
	}
	if out.Resume != nil && len(*out.Resume) == 1 && (*out.Resume)[0].LastPlayed == "" {
		t.Errorf("resume[0].last_played is empty, want formatted LastPlayedDate: %+v", (*out.Resume)[0])
	}
	if out.Sessions != nil {
		t.Errorf("sessions = %+v, want absent for action resume", out.Sessions)
	}
	if gotEndpoint != "/UserItems/Resume" {
		t.Errorf("endpoint = %q, want /UserItems/Resume", gotEndpoint)
	}
	if gotParams.Has("Fields") {
		t.Errorf("Fields = %q, want omitted so resume does not fetch full Overviews", gotParams.Get("Fields"))
	}
	for key, want := range map[string]string{
		"UserId":         "test-user-id",
		"EnableImages":   "false",
		"EnableUserData": "true",
	} {
		if got := gotParams.Get(key); got != want {
			t.Errorf("param %s = %q, want %q", key, got, want)
		}
	}
}

func TestSessions_ListAndResumeFiltersScopeAndTranscode(t *testing.T) {
	var lastSessParams url.Values
	var lastResumeParams url.Values
	forbidUsers := false

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				if forbidUsers {
					return &jf.APIError{StatusCode: http.StatusForbidden, Body: "Forbidden"}
				}
				return jsonInto([]map[string]any{
					{"Id": "u-admin", "Name": "ReaderOne"},
					{"Id": "u-guest", "Name": "ReaderTwo"},
				}, dest)
			case "/Library/VirtualFolders":
				return jsonInto([]map[string]any{
					{"Name": "Movies", "ItemId": "lib-movies"},
				}, dest)
			case "/Sessions":
				lastSessParams = params
				return jsonInto([]map[string]any{
					{
						"Id":                    "sess-tv",
						"DeviceName":            "Living Room TV",
						"DeviceId":              "dev-tv-1",
						"DeviceType":            "AndroidTV",
						"Client":                "Jellyfin Android TV",
						"UserId":                "u-admin",
						"UserName":              "ReaderOne",
						"IsActive":              true,
						"SupportsRemoteControl": true,
						"AdditionalUsers":       []map[string]any{{"UserId": "u-guest", "UserName": "ReaderTwo"}},
						"Capabilities": map[string]any{
							"SupportsMediaControl": true,
							"SupportedCommands":    []string{"Mute", "SetVolume", "DisplayMessage"},
						},
						"NowPlayingItem": map[string]any{
							"Id":           "m-1",
							"Name":         "Harbor Light",
							"Type":         "Movie",
							"RunTimeTicks": int64(7200 * jf.TicksPerSecond),
						},
						"NowViewingItem": map[string]any{
							"Id":   "s-1",
							"Name": "Beacon Point",
							"Type": "Series",
						},
						"NowPlayingQueue": []map[string]any{{"Id": "m-1"}, {"Id": "m-2"}},
						"PlayState": map[string]any{
							"IsPaused":   false,
							"PlayMethod": "Transcode",
						},
						"TranscodingInfo": map[string]any{
							"VideoCodec":               "h264",
							"AudioCodec":               "aac",
							"Container":                "ts",
							"IsVideoDirect":            false,
							"IsAudioDirect":            false,
							"HardwareAccelerationType": "nvenc",
							"Width":                    1920,
							"Height":                   1080,
							"Framerate":                59.94,
							"CompletionPercentage":     42.5,
							"AudioChannels":            6,
						},
					},
				}, dest)
			case "/UserItems/Resume":
				lastResumeParams = params
				if params.Get("UserId") == "u-guest" {
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id":           "m-1",
							"Name":         "Harbor Light",
							"Type":         "Movie",
							"RunTimeTicks": int64(7200 * jf.TicksPerSecond),
							"UserData": map[string]any{
								"PlayedPercentage":      50.0,
								"PlaybackPositionTicks": int64(3600 * jf.TicksPerSecond),
								"PlayCount":             2,
								"LastPlayedDate":        "2026-11-20T04:00:00Z",
							},
						},
					},
					"TotalRecordCount": 1,
				}, dest)
			}
			return nil
		},
	}

	// 1. list with active_within_seconds, device_id (matched locally by ID or name), AdditionalUsers match, hw_accel, supported_commands, queue_length, now_viewing.
	listOut := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action":                "list",
		"user_id":               "ReaderTwo",
		"active_within_seconds": 3600,
		"device_id":             "living room",
	}))
	if lastSessParams.Get("activeWithinSeconds") != "3600" || lastSessParams.Has("deviceId") {
		t.Errorf("session params = %v", lastSessParams)
	}
	if listOut.Sessions == nil || len(*listOut.Sessions) != 1 {
		t.Fatalf("expected AdditionalUsers match, got %+v", listOut.Sessions)
	}
	s0 := (*listOut.Sessions)[0]
	if s0.TranscodingInfo == nil || s0.TranscodingInfo.HardwareAccel != "nvenc" || s0.TranscodingInfo.Resolution != "1920x1080" || s0.TranscodingInfo.AudioChannels != 6 {
		t.Errorf("transcoding_info = %+v", s0.TranscodingInfo)
	}
	if s0.NowViewing == nil || s0.NowViewing.Name != "Beacon Point" || s0.QueueLength == nil || *s0.QueueLength != 2 || len(s0.SupportedCommands) != 3 {
		t.Errorf("session details = %+v", s0)
	}

	// 2. Non-admin /Users 403 adds own-session disclosure note on unfiltered list.
	forbidUsers = true
	nonAdminOut := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{"action": "list"}))
	if !strings.Contains(strings.Join(nonAdminOut.Notes, " "), "Non-administrator token") {
		t.Errorf("expected non-admin note, got %v", nonAdminOut.Notes)
	}
	forbidUsers = false

	// 3. Reject cross-action params (limit on list, active_within_seconds on resume, Series in include_item_types).
	for _, bad := range []map[string]any{
		{"action": "list", "limit": 10},
		{"action": "resume", "active_within_seconds": 60},
		{"action": "resume", "include_item_types": "Series"},
	} {
		if res := callTool(t, mc, "", "jellyfin_sessions", bad); !res.IsError {
			t.Errorf("expected error for %v, got %s", bad, resultText(t, res))
		}
	}

	// 4. resume with include_item_types, parent_id (library name), search_term, exclude_active_sessions, position_seconds, remaining_minutes, play_count.
	resOut := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action":                  "resume",
		"include_item_types":      "Movie",
		"parent_id":               "Movies",
		"search_term":             "Harbor",
		"exclude_active_sessions": true,
	}))
	if lastResumeParams.Get("IncludeItemTypes") != "Movie" || lastResumeParams.Get("ParentId") != "lib-movies" || lastResumeParams.Get("SearchTerm") != "Harbor" || lastResumeParams.Get("ExcludeActiveSessions") != "true" {
		t.Errorf("resume params = %v", lastResumeParams)
	}
	if resOut.Resume == nil || len(*resOut.Resume) != 1 {
		t.Fatalf("resume = %+v", resOut)
	}
	r0 := (*resOut.Resume)[0]
	if r0.Position != "1:00:00" || r0.PositionSeconds == nil || *r0.PositionSeconds != 3600 || r0.RemainingMinutes == nil || *r0.RemainingMinutes != 60 || r0.PlayCount == nil || *r0.PlayCount != 2 {
		t.Errorf("resume item = %+v", r0)
	}
	if !strings.Contains(resOut.ActionScope, "excludes unstarted Next Up episodes") {
		t.Errorf("action_scope = %q", resOut.ActionScope)
	}

	// 5. Household resume (user_id='all') covers all enabled users and tags items with user.
	allOut := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action":  "resume",
		"user_id": "all",
	}))
	if allOut.User != "all" || allOut.Resume == nil || len(*allOut.Resume) != 1 || (*allOut.Resume)[0].User != "ReaderOne" {
		t.Errorf("household resume = %+v", allOut)
	}
	if !strings.Contains(allOut.ActionScope, "ReaderOne, ReaderTwo") || !strings.Contains(strings.Join(allOut.Notes, " "), "ReaderTwo") {
		t.Errorf("household scope/notes = %q / %v", allOut.ActionScope, allOut.Notes)
	}
}

func TestSessions_HouseholdFairQuotaDefaultPlayableTypesAndHints(t *testing.T) {
	var seenIncludeTypes []string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "u-alice", "Name": "Alice"},
					{"Id": "u-bob", "Name": "Bob"},
					{"Id": "u-carol", "Name": "Carol"},
				}, dest)
			case "/Sessions":
				return jsonInto([]map[string]any{
					{"Id": "s1", "DeviceName": "Living Room TV", "Client": "Android TV", "UserName": "Alice"},
					{"Id": "s2", "DeviceName": "Living Room TV", "Client": "Android TV", "UserName": "Bob"},
				}, dest)
			case "/UserItems/Resume":
				seenIncludeTypes = append(seenIncludeTypes, params.Get("IncludeItemTypes"))
				if params.Get("SearchTerm") == "FinishedFilm" {
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				}
				switch params.Get("UserId") {
				case "u-alice":
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "a1", "Name": "Show A1", "Type": "Episode", "UserData": map[string]any{"PlayedPercentage": 20.0, "LastPlayedDate": "2026-11-25T10:00:00Z"}},
							{"Id": "a2", "Name": "Show A2", "Type": "Episode", "UserData": map[string]any{"PlayedPercentage": 30.0, "LastPlayedDate": "2026-11-24T10:00:00Z"}},
							{"Id": "a3", "Name": "Show A3", "Type": "Episode", "UserData": map[string]any{"PlayedPercentage": 40.0, "LastPlayedDate": "2026-11-23T10:00:00Z"}},
						},
						"TotalRecordCount": 5,
					}, dest)
				case "u-bob":
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "b1", "Name": "Movie B1", "Type": "Movie", "UserData": map[string]any{"PlayedPercentage": 65.0, "LastPlayedDate": "2026-11-10T10:00:00Z"}},
						},
						"TotalRecordCount": 1,
					}, dest)
				default:
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				}
			}
			return nil
		},
	}

	// 1. Fair household representation under limit=3 keeps Bob represented despite Alice having 3 newer items.
	allOut := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action":  "resume",
		"user_id": "all",
		"limit":   3,
	}))
	if len(seenIncludeTypes) == 0 || seenIncludeTypes[0] != "Movie,Episode,Video,MusicVideo,Audio,Book,AudioBook" {
		t.Errorf("expected default playable IncludeItemTypes, got %v", seenIncludeTypes)
	}
	if allOut.Resume == nil || len(*allOut.Resume) != 3 {
		t.Fatalf("expected 3 items, got %+v", allOut.Resume)
	}
	var gotAlice, gotBob int
	for _, it := range *allOut.Resume {
		switch it.User {
		case "Alice":
			gotAlice++
		case "Bob":
			gotBob++
		}
	}
	if gotAlice != 2 || gotBob != 1 {
		t.Errorf("expected fair representation (2 Alice, 1 Bob), got Alice=%d Bob=%d (%+v)", gotAlice, gotBob, *allOut.Resume)
	}
	joinedNotes := strings.Join(allOut.Notes, " | ")
	if !strings.Contains(joinedNotes, "Per-user in-progress totals: Alice: 5, Bob: 1.") {
		t.Errorf("missing per-user totals note: %s", joinedNotes)
	}
	if !strings.Contains(joinedNotes, "Users with 0 matching in-progress items: Carol.") || strings.Contains(joinedNotes, "0 matching in-progress items: Bob") {
		t.Errorf("unexpected empty-users note: %s", joinedNotes)
	}

	// 2. Zero-match search_term points to jellyfin_playback_stats played_status.
	zeroSearch := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action":      "resume",
		"user_id":     "Alice",
		"search_term": "FinishedFilm",
	}))
	if !hasNote(zeroSearch.Notes, "jellyfin_playback_stats") || !hasNote(zeroSearch.Notes, "played_status") {
		t.Errorf("expected played_status hint on 0-match search_term, got %v", zeroSearch.Notes)
	}

	// 3. list with user_id='all', device_id=username hint & deduped connected devices, and unknown user_id hint.
	listAll := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action":  "list",
		"user_id": "all",
	}))
	if !hasNote(listAll.Notes, "action='resume' with user_id='all'") {
		t.Errorf("expected resume user_id='all' hint on list user_id='all', got %v", listAll.Notes)
	}
	devUserMismatch := structured[jf.SessionsOutput](t, callTool(t, mc, "", "jellyfin_sessions", map[string]any{
		"action":    "list",
		"device_id": "Alice",
	}))
	devNote := strings.Join(devUserMismatch.Notes, " ")
	if !strings.Contains(devNote, `user_id="Alice"`) || strings.Count(devNote, "Living Room TV") != 1 {
		t.Errorf("expected user_id hint and deduped device list, got %s", devNote)
	}
	badUser := callTool(t, mc, "", "jellyfin_sessions", map[string]any{"action": "list", "user_id": "NobodyHere"})
	if !badUser.IsError || !strings.Contains(resultText(t, badUser), "omit user_id to list all currently connected sessions") {
		t.Errorf("expected omit user_id hint on list unknown user, got %s", resultText(t, badUser))
	}
}

func TestPlaybackControl_DisplayContent(t *testing.T) {
	var itemEndpoint string
	var itemParams url.Values
	var viewEndpoint string
	var viewParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint == "/Sessions" {
				return answerSessions(dest)
			}
			itemEndpoint, itemParams = endpoint, params
			return jsonInto(map[string]any{"Id": "item-123", "Name": "Test Movie", "Type": "Movie"}, dest)
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, _ any) error {
			viewEndpoint, viewParams = endpoint, params
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_playback", map[string]any{
		"session_id": "session-1",
		"action":     "DisplayContent",
		"item_id":    "item-123",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if itemEndpoint != "/Items/item-123" {
		t.Errorf("item lookup endpoint = %q, want /Items/item-123", itemEndpoint)
	}
	if q := itemParams.Encode(); q != "UserId=test-user-id" {
		t.Errorf("item lookup query = %q, want UserId=test-user-id", q)
	}
	if viewEndpoint != "/Sessions/session-1/Viewing" {
		t.Errorf("viewing endpoint = %q, want /Sessions/session-1/Viewing", viewEndpoint)
	}
	if got := viewParams.Get("itemName"); got != "Test Movie" {
		t.Errorf("itemName = %q, want Test Movie", got)
	}
}

func TestPlaybackControl_SetVolume(t *testing.T) {
	var calls int
	var gotEndpoint string
	var gotParams url.Values
	var gotBody any
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error { return answerSessions(dest) },
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			calls++
			gotEndpoint, gotParams, gotBody = endpoint, params, body
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_playback", map[string]any{
		"session_id": "session-1",
		"action":     "SetVolume",
		"volume":     35,
	})

	if text := resultText(t, result); result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if calls != 1 {
		t.Fatalf("requests sent = %d, want 1", calls)
	}
	if gotEndpoint != "/Sessions/session-1/Command" {
		t.Errorf("endpoint = %q, want /Sessions/session-1/Command", gotEndpoint)
	}
	if len(gotParams) != 0 {
		t.Errorf("query = %q, want none", gotParams.Encode())
	}
	body, err := json.Marshal(gotBody)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"Arguments":{"Volume":"35"},"Name":"SetVolume"}`; string(body) != want {
		t.Errorf("body = %s, want %s", body, want)
	}
}

func TestPlaybackControl_SetVolumeValidation(t *testing.T) {
	tests := []struct {
		name    string
		volume  any // nil omits the argument
		wantErr bool
	}{
		{name: "missing", volume: nil, wantErr: true},
		{name: "below range", volume: -1, wantErr: true},
		{name: "above range", volume: 101, wantErr: true},
		{name: "minimum", volume: 0},
		{name: "maximum", volume: 100},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls int
			mc := &mockClient{
				getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error { return answerSessions(dest) },
				postNoContentFunc: func(context.Context, string, url.Values, any) error {
					calls++
					return nil
				},
			}
			args := map[string]any{"session_id": "session-1", "action": "SetVolume"}
			if tt.volume != nil {
				args["volume"] = tt.volume
			}

			result := callTool(t, mc, "", "jellyfin_playback", args)

			text := resultText(t, result)
			if result.IsError != tt.wantErr {
				t.Fatalf("IsError = %v, want %v: %s", result.IsError, tt.wantErr, text)
			}
			wantCalls := 1
			if tt.wantErr {
				wantCalls = 0
			}
			if calls != wantCalls {
				t.Errorf("requests sent = %d, want %d", calls, wantCalls)
			}
		})
	}
}

func TestPlaybackTools_NoSyncPlayTool(t *testing.T) {
	cs := newTestSession(t, &mockClient{}, "")
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal("ListTools:", err)
	}
	for _, tool := range res.Tools {
		if strings.Contains(tool.Name, "syncplay") {
			t.Errorf("tool %q is registered; SyncPlay is covered by jellyfin://guides/syncplay and the syncplay-help prompt", tool.Name)
		}
	}
}

// toolNamePattern matches the tool names a guide or prompt tells the model to call.
var toolNamePattern = regexp.MustCompile(`jellyfin_[a-z_]+`)

// assertNamesRegisteredTools fails when text refers to a tool that tools/list does not offer.
func assertNamesRegisteredTools(t *testing.T, cs *mcp.ClientSession, what, text string) {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal("ListTools:", err)
	}
	registered := make(map[string]bool, len(res.Tools))
	for _, tool := range res.Tools {
		registered[tool.Name] = true
	}
	for _, name := range toolNamePattern.FindAllString(text, -1) {
		if !registered[name] {
			t.Errorf("%s refers to %s, which is not a registered tool", what, name)
		}
	}
}

func TestSyncPlayGuide_ListedAndReadable(t *testing.T) {
	const uri = "jellyfin://guides/syncplay"
	cs := newFullSession(t, &mockClient{})

	list, err := cs.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal("ListResources:", err)
	}
	var listed *mcp.Resource
	for _, r := range list.Resources {
		if r.URI == uri {
			listed = r
		}
	}
	if listed == nil {
		t.Fatalf("%s is not listed", uri)
	}
	if listed.MIMEType != "text/markdown" || listed.Title == "" || listed.Description == "" {
		t.Errorf("listing = %+v, want text/markdown with a title and description", listed)
	}

	read, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		t.Fatal("ReadResource:", err)
	}
	if len(read.Contents) != 1 {
		t.Fatalf("got %d contents, want 1", len(read.Contents))
	}
	text := read.Contents[0].Text
	for _, want := range []string{"# SyncPlay", "SyncPlayAccess", "WebSocket", "## Common Problems", "API key"} {
		if !strings.Contains(text, want) {
			t.Errorf("guide is missing %q", want)
		}
	}
	assertNamesRegisteredTools(t, cs, "the SyncPlay guide", text)
}

func TestSyncPlayHelpPrompt_ListedAndRenders(t *testing.T) {
	cs := newFullSession(t, &mockClient{})

	list, err := cs.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal("ListPrompts:", err)
	}
	var listed *mcp.Prompt
	for _, p := range list.Prompts {
		if p.Name == "syncplay-help" {
			listed = p
		}
	}
	if listed == nil {
		t.Fatal("syncplay-help is not listed")
	}
	if listed.Title == "" || listed.Description == "" {
		t.Errorf("listing = %+v, want a title and description", listed)
	}

	tests := []struct {
		name string
		args map[string]string
		want []string
	}{
		{
			name: "setup",
			want: []string{"jellyfin://guides/syncplay", "jellyfin_sessions", "sync_play_access", "SyncPlayAccess", "creating a group"},
		},
		{
			name: "troubleshoot",
			args: map[string]string{"problem": "the group stays paused"},
			want: []string{"jellyfin://guides/syncplay", "\"the group stays paused\"", "log_file", "jellyfin://guides/remote-access"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: "syncplay-help", Arguments: tt.args})
			if err != nil {
				t.Fatal("GetPrompt:", err)
			}
			if len(res.Messages) != 1 {
				t.Fatalf("got %d messages, want 1", len(res.Messages))
			}
			tc, ok := res.Messages[0].Content.(*mcp.TextContent)
			if !ok {
				t.Fatalf("content is %T, want *mcp.TextContent", res.Messages[0].Content)
			}
			for _, want := range tt.want {
				if !strings.Contains(tc.Text, want) {
					t.Errorf("prompt is missing %q:\n%s", want, tc.Text)
				}
			}
			assertNamesRegisteredTools(t, cs, "the syncplay-help prompt", tc.Text)
		})
	}
}

// answerSessions fills dest with one controllable session, session-1, the way
// GET /Sessions lists it.
func answerSessions(dest any) error {
	return jsonInto([]map[string]any{{
		"Id": "session-1", "DeviceName": "Living Room", "Client": "Test Client",
		"Capabilities": map[string]any{"SupportsMediaControl": true},
	}}, dest)
}

func TestPlaybackControl_AllActionsValidationAndSessionGuards(t *testing.T) {
	const (
		movieID  = "10000000000000000000000000000001"
		seasonID = "20000000000000000000000000000002"
		sessHex  = "87fa2d1b3ff400a847e4d01e10a3c2f4"
		sessDash = "87fa2d1b-3ff4-00a8-47e4-d01e10a3c2f4"
	)

	t.Run("parameter validation runs before session lookup", func(t *testing.T) {
		sessionFetches := 0
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
				if endpoint == "/Sessions" {
					sessionFetches++
				}
				return nil
			},
		}
		badCases := []struct {
			name string
			args map[string]any
			want string
		}{
			{
				name: "PlayNow item_ids and item_id conflict",
				args: map[string]any{"action": "PlayNow", "session_id": "Missing TV", "item_ids": []any{movieID}, "item_id": seasonID},
				want: "was not checked yet",
			},
			{
				name: "PlayNow start_index out of bounds",
				args: map[string]any{"action": "PlayNow", "session_id": "Missing TV", "item_ids": []any{movieID}, "start_index": 2},
				want: "start_index must be between 0 and 0",
			},
			{
				name: "DisplayContent multiple item_ids",
				args: map[string]any{"action": "DisplayContent", "session_id": "Missing TV", "item_ids": []any{movieID, seasonID}},
				want: "DisplayContent accepts a single item_id",
			},
			{
				name: "DisplayContent whitespace item_id",
				args: map[string]any{"action": "DisplayContent", "session_id": "Missing TV", "item_id": "   "},
				want: "item_id is required for DisplayContent",
			},
			{
				name: "DisplayContent item_id and item_ids conflict",
				args: map[string]any{"action": "DisplayContent", "session_id": "Missing TV", "item_id": movieID, "item_ids": []any{movieID}},
				want: "do not pass both item_id and item_ids",
			},
			{
				name: "Seek negative ticks",
				args: map[string]any{"action": "Seek", "session_id": "Missing TV", "seek_position_ticks": -5},
				want: "less than 0",
			},
			{
				name: "Seek invalid clock position",
				args: map[string]any{"action": "Seek", "session_id": "Missing TV", "position": "1:99:00"},
				want: "Invalid position",
			},
			{
				name: "Seek conflicting position and offset_seconds",
				args: map[string]any{"action": "Seek", "session_id": "Missing TV", "position": "1:05:30", "offset_seconds": 30},
				want: "Conflicting parameters for Seek",
			},
			{
				name: "SendMessage whitespace only",
				args: map[string]any{"action": "SendMessage", "session_id": "Missing TV", "message": "   \t  "},
				want: "message text is required",
			},
			{
				name: "SendMessage over 1000 runes",
				args: map[string]any{"action": "SendMessage", "session_id": "Missing TV", "message": strings.Repeat("a", 1001)},
				want: "exceeds maximum length",
			},
			{
				name: "Pause stray volume rejected",
				args: map[string]any{"action": "Pause", "session_id": "Missing TV", "volume": 40},
				want: "do not apply",
			},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				res := callTool(t, mc, "", "jellyfin_playback", tc.args)
				if !res.IsError || !strings.Contains(resultText(t, res), tc.want) {
					t.Errorf("got IsError=%v text=%q, want substring %q", res.IsError, resultText(t, res), tc.want)
				}
			})
		}
		if sessionFetches != 0 {
			t.Errorf("/Sessions fetched %d times on invalid local params, want 0", sessionFetches)
		}
	})

	t.Run("all 19 actions dispatch with structured output, item verification, SupportedCommands, and active-playback guards", func(t *testing.T) {
		var itemLookupUsers []string
		var posted []string
		var viewedParams url.Values
		postErr := error(nil)

		sessions := func() []map[string]any {
			return []map[string]any{
				{
					"Id":                    sessHex,
					"DeviceName":            "Den Screen",
					"Client":                "Jellyfin TV",
					"UserId":                "uid-den",
					"UserName":              "nadia",
					"SupportsRemoteControl": true,
					"Capabilities": map[string]any{
						"SupportsMediaControl": true,
						"SupportedCommands": []any{
							"Mute", "Unmute", "ToggleMute", "SetVolume",
							"DisplayMessage", "GoHome", "GoToSettings",
							"ChannelUp", "ChannelDown", "DisplayContent",
						},
					},
					"NowPlayingItem": map[string]any{
						"Id":           movieID,
						"Name":         "Harbor Light",
						"Type":         "Movie",
						"RunTimeTicks": int64(3600 * jf.TicksPerSecond),
					},
					"PlayState": map[string]any{
						"IsPaused":      false,
						"IsMuted":       true,
						"CanSeek":       true,
						"PositionTicks": int64(600 * jf.TicksPerSecond),
						"VolumeLevel":   70,
					},
				},
				{
					"Id":         "sess-idle-limited",
					"DeviceName": "Hall Speaker",
					"Client":     "Minimal Player",
					"UserId":     "uid-hall",
					"UserName":   "tariq",
					"Capabilities": map[string]any{
						"SupportsMediaControl": true,
						"SupportedCommands":    []any{"GoHome"},
					},
				},
				{
					"Id":         "sess-live-unseekable",
					"DeviceName": "Patio Display",
					"Client":     "Jellyfin TV",
					"UserName":   "nadia",
					"Capabilities": map[string]any{
						"SupportsMediaControl": true,
					},
					"NowPlayingItem": map[string]any{
						"Id":   "chan-7",
						"Name": "Channel Seven",
						"Type": "TvChannel",
					},
					"PlayState": map[string]any{
						"IsPaused": false,
						"CanSeek":  false,
					},
				},
			}
		}

		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
				switch endpoint {
				case "/Sessions":
					return jsonInto(sessions(), dest)
				case "/Items":
					itemLookupUsers = append(itemLookupUsers, params.Get("UserId"))
					var found []map[string]any
					for _, id := range strings.Split(params.Get("Ids"), ",") {
						switch jf.NormalizeID(id) {
						case movieID:
							found = append(found, map[string]any{"Id": movieID, "Name": "Harbor Light", "Type": "Movie"})
						case seasonID:
							found = append(found, map[string]any{"Id": seasonID, "Name": "Season 2", "Type": "Season", "SeriesName": "Beacon Point", "IsFolder": true})
						}
					}
					return jsonInto(map[string]any{"Items": found, "TotalRecordCount": len(found)}, dest)
				case "/Items/" + movieID, "/Items/10000000-0000-0000-0000-000000000001":
					itemLookupUsers = append(itemLookupUsers, params.Get("UserId"))
					return jsonInto(map[string]any{"Id": movieID, "Name": "Harbor Light", "Type": "Movie"}, dest)
				}
				return nil
			},
			postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, _ any) error {
				if postErr != nil {
					return postErr
				}
				posted = append(posted, endpoint)
				if strings.HasSuffix(endpoint, "/Viewing") {
					viewedParams = params
				}
				return nil
			},
		}

		// Dashed GUID resolves to sessHex; PlayNow reports interrupted item and container expansion.
		playOut := structured[jf.PlaybackCommandOutput](t, callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":     "PlayNow",
			"session_id": sessDash,
			"item_id":    seasonID,
		}))
		if playOut.Status != "relayed" || !playOut.ContainerExpanded || !strings.Contains(playOut.InterruptedItem, "Harbor Light") || !strings.Contains(playOut.Summary, "jellyfin_sessions list") {
			t.Errorf("PlayNow output = %+v, want relayed with container_expanded and interrupted Harbor Light", playOut)
		}

		// PlayNext and PlayLast distinguish queueing from starting playback.
		nextOut := structured[jf.PlaybackCommandOutput](t, callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":     "PlayNext",
			"session_id": sessHex,
			"item_ids":   []any{movieID},
		}))
		if nextOut.Status != "queued_next" || strings.Contains(nextOut.Summary, "Playback started") {
			t.Errorf("PlayNext output = %+v, want queued_next without 'Playback started'", nextOut)
		}
		lastOut := structured[jf.PlaybackCommandOutput](t, callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":     "PlayLast",
			"session_id": sessHex,
			"item_ids":   []any{movieID},
		}))
		if lastOut.Status != "queued_last" {
			t.Errorf("PlayLast status = %q, want queued_last", lastOut.Status)
		}

		// Unknown item ID on PlayNow is rejected before POST /Playing.
		badItem := callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":     "PlayNow",
			"session_id": sessHex,
			"item_ids":   []any{"99999999999999999999999999999999"},
		})
		if !badItem.IsError || !strings.Contains(resultText(t, badItem), "Unknown or inaccessible item ID") {
			t.Errorf("missing item error = %q, want Unknown or inaccessible item ID", resultText(t, badItem))
		}

		// Transport, volume, message, UI, and DisplayContent succeed on Den Screen.
		for _, tc := range []struct {
			action string
			extra  map[string]any
		}{
			{"Pause", nil},
			{"Unpause", nil},
			{"Stop", nil},
			{"NextTrack", nil},
			{"PreviousTrack", nil},
			{"Seek", map[string]any{"seek_position_ticks": int64(900 * jf.TicksPerSecond)}},
			{"Mute", nil},
			{"Unmute", nil},
			{"ToggleMute", nil},
			{"SetVolume", map[string]any{"volume": 45}},
			{"SendMessage", map[string]any{"message": " Dinner is ready "}},
			{"GoHome", nil},
			{"GoToSettings", nil},
			{"ChannelUp", nil},
			{"ChannelDown", nil},
			{"DisplayContent", map[string]any{"item_id": "  10000000-0000-0000-0000-000000000001  "}},
		} {
			args := map[string]any{"action": tc.action, "session_id": sessHex}
			for k, v := range tc.extra {
				args[k] = v
			}
			res := callTool(t, mc, "", "jellyfin_playback", args)
			if res.IsError {
				t.Fatalf("%s failed: %s", tc.action, resultText(t, res))
			}
			out := structured[jf.PlaybackCommandOutput](t, res)
			if tc.action == "Seek" && out.Position != "0:15:00" {
				t.Errorf("Seek position = %q, want 0:15:00", out.Position)
			}
			if tc.action == "SetVolume" && (out.PreviousVolume == nil || *out.PreviousVolume != 70) {
				t.Errorf("SetVolume previous_volume = %v, want 70", out.PreviousVolume)
			}
			if tc.action == "ToggleMute" && (out.PreviousMuted == nil || !*out.PreviousMuted) {
				t.Errorf("ToggleMute previous_muted = %v, want true", out.PreviousMuted)
			}
		}
		if viewedParams.Get("itemId") != movieID {
			t.Errorf("DisplayContent itemId = %q, want canonical %q", viewedParams.Get("itemId"), movieID)
		}
		if len(itemLookupUsers) == 0 || itemLookupUsers[len(itemLookupUsers)-1] != "uid-den" {
			t.Errorf("DisplayContent UserId lookups = %v, want session user uid-den", itemLookupUsers)
		}

		// Idle session rejects transport/Seek; unsupported commands reject Mute/SendMessage/DisplayContent.
		idlePause := callTool(t, mc, "", "jellyfin_playback", map[string]any{"action": "Pause", "session_id": "sess-idle-limited"})
		if !idlePause.IsError || !strings.Contains(resultText(t, idlePause), "nothing playing") {
			t.Errorf("idle Pause = %q, want nothing playing error", resultText(t, idlePause))
		}
		unsupMute := callTool(t, mc, "", "jellyfin_playback", map[string]any{"action": "Mute", "session_id": "sess-idle-limited"})
		if !unsupMute.IsError || !strings.Contains(resultText(t, unsupMute), "does not support 'Mute'") {
			t.Errorf("unsupported Mute = %q, want SupportedCommands rejection", resultText(t, unsupMute))
		}
		unsupMsg := callTool(t, mc, "", "jellyfin_playback", map[string]any{"action": "SendMessage", "session_id": "sess-idle-limited", "message": "Hi"})
		if !unsupMsg.IsError || !strings.Contains(resultText(t, unsupMsg), "DisplayMessage") {
			t.Errorf("unsupported SendMessage = %q, want DisplayMessage rejection", resultText(t, unsupMsg))
		}

		// Unseekable stream and out-of-range runtime seek are rejected.
		noSeek := callTool(t, mc, "", "jellyfin_playback", map[string]any{"action": "Seek", "session_id": "sess-live-unseekable", "seek_position_ticks": int64(30 * jf.TicksPerSecond)})
		if !noSeek.IsError || !strings.Contains(resultText(t, noSeek), "can_seek is false") {
			t.Errorf("unseekable Seek = %q, want can_seek is false error", resultText(t, noSeek))
		}
		overSeek := callTool(t, mc, "", "jellyfin_playback", map[string]any{"action": "Seek", "session_id": sessHex, "seek_position_ticks": int64(4000 * jf.TicksPerSecond)})
		if !overSeek.IsError || !strings.Contains(resultText(t, overSeek), "exceeds runtime") {
			t.Errorf("over-runtime Seek = %q, want exceeds runtime error", resultText(t, overSeek))
		}

		// HTTP 403 maps to Jellyfin remote-control policy guidance.
		postErr = &jf.APIError{StatusCode: http.StatusForbidden, Body: "forbidden"}
		forbid := callTool(t, mc, "", "jellyfin_playback", map[string]any{"action": "SendMessage", "session_id": sessHex, "message": "Hello"})
		if !forbid.IsError || !strings.Contains(resultText(t, forbid), "Allow remote control of other users") {
			t.Errorf("403 error = %q, want remote-control policy hint", resultText(t, forbid))
		}
	})

	t.Run("duplicate device names distinguish non-controllable from ambiguous controllable", func(t *testing.T) {
		var sessionList []map[string]any
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if endpoint == "/Sessions" {
					return jsonInto(sessionList, dest)
				}
				return nil
			},
		}

		// two non-controllable sessions on the same device name refuse as non-controllable.
		sessionList = []map[string]any{
			{"Id": "s1", "DeviceName": "Shared Tablet", "Client": "Web", "Capabilities": map[string]any{"SupportsMediaControl": false}},
			{"Id": "s2", "DeviceName": "Shared Tablet", "Client": "Web", "Capabilities": map[string]any{"SupportsMediaControl": false}},
		}
		nonCtrl := callTool(t, mc, "", "jellyfin_playback", map[string]any{"action": "GoHome", "session_id": "Shared Tablet"})
		if !nonCtrl.IsError || !strings.Contains(resultText(t, nonCtrl), "accept remote control") {
			t.Errorf("non-controllable error = %q, want non-controllable refusal", resultText(t, nonCtrl))
		}

		// two controllable sessions on the same device name list candidate IDs and users.
		sessionList = []map[string]any{
			{"Id": "sess-alpha", "DeviceName": "Family TV", "Client": "Android TV", "UserName": "omar", "Capabilities": map[string]any{"SupportsMediaControl": true}},
			{"Id": "sess-beta", "DeviceName": "Family TV", "Client": "Jellyfin Web", "UserName": "mei", "Capabilities": map[string]any{"SupportsMediaControl": true}},
		}
		ambig := callTool(t, mc, "", "jellyfin_playback", map[string]any{"action": "GoHome", "session_id": "Family TV"})
		text := resultText(t, ambig)
		if !ambig.IsError || !strings.Contains(text, "sess-alpha") || !strings.Contains(text, "sess-beta") || !strings.Contains(text, "omar") || !strings.Contains(text, "mei") {
			t.Errorf("ambiguous device error = %q, want candidate IDs and usernames", text)
		}
	})

	t.Run("expanded play options, shuffle/mix, stream switching, bitrate, message header/timeout, and Seek position/offset_seconds", func(t *testing.T) {
		var lastEndpoint string
		var lastParams url.Values
		var lastBody map[string]any

		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
				switch endpoint {
				case "/Sessions":
					return jsonInto([]map[string]any{{
						"Id":                    sessHex,
						"DeviceName":            "Den Screen",
						"Client":                "Jellyfin TV",
						"UserId":                "uid-den",
						"UserName":              "nadia",
						"SupportsRemoteControl": true,
						"Capabilities": map[string]any{
							"SupportsMediaControl": true,
							"SupportedCommands": []any{
								"VolumeUp", "VolumeDown", "SetAudioStreamIndex", "SetSubtitleStreamIndex",
								"SetMaxStreamingBitrate", "DisplayMessage", "GoHome",
							},
						},
						"NowPlayingItem": map[string]any{
							"Id":           movieID,
							"Name":         "Harbor Light",
							"Type":         "Movie",
							"RunTimeTicks": int64(7200 * jf.TicksPerSecond),
						},
						"PlayState": map[string]any{
							"IsPaused":      false,
							"CanSeek":       true,
							"PositionTicks": int64(600 * jf.TicksPerSecond),
							"VolumeLevel":   55,
						},
					}}, dest)
				case "/Items":
					return jsonInto(map[string]any{
						"Items":            []map[string]any{{"Id": movieID, "Name": "Harbor Light", "Type": "Movie"}},
						"TotalRecordCount": 1,
					}, dest)
				}
				return nil
			},
			postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
				lastEndpoint = endpoint
				lastParams = params
				if m, ok := body.(map[string]any); ok {
					lastBody = m
				} else {
					lastBody = nil
				}
				return nil
			},
		}

		// PlayNow with position, media_source_id, audio_stream_index, and subtitle_stream_index; allowed under --disable-destructive.
		mc.disableDestructive = true
		playRes := callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":                "PlayNow",
			"session_id":            sessHex,
			"item_id":               movieID,
			"position":              "0:02:05",
			"media_source_id":       "ms-4k",
			"audio_stream_index":    2,
			"subtitle_stream_index": 4,
		})
		mc.disableDestructive = false
		if playRes.IsError {
			t.Fatalf("PlayNow with stream options failed: %s", resultText(t, playRes))
		}
		if lastParams.Get("StartPositionTicks") != strconv.FormatInt(125*jf.TicksPerSecond, 10) ||
			lastParams.Get("MediaSourceId") != "ms-4k" ||
			lastParams.Get("AudioStreamIndex") != "2" ||
			lastParams.Get("SubtitleStreamIndex") != "4" {
			t.Errorf("PlayNow params = %v", lastParams)
		}

		// PlayShuffle and PlayInstantMix pass PlayCommand.
		for _, act := range []string{"PlayShuffle", "PlayInstantMix"} {
			r := callTool(t, mc, "", "jellyfin_playback", map[string]any{
				"action":     act,
				"session_id": sessHex,
				"item_id":    movieID,
			})
			if r.IsError || lastParams.Get("PlayCommand") != act {
				t.Errorf("%s result=%s PlayCommand=%q", act, resultText(t, r), lastParams.Get("PlayCommand"))
			}
		}

		// Transport commands PlayPause, Rewind, FastForward and volume step VolumeUp, VolumeDown.
		for _, act := range []string{"PlayPause", "Rewind", "FastForward", "VolumeUp", "VolumeDown"} {
			r := callTool(t, mc, "", "jellyfin_playback", map[string]any{
				"action":     act,
				"session_id": sessHex,
			})
			if r.IsError {
				t.Errorf("%s failed: %s", act, resultText(t, r))
			}
		}

		// SetAudioStreamIndex, SetSubtitleStreamIndex (-1 turns subtitles off), SetMaxStreamingBitrate.
		audRes := callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":             "SetAudioStreamIndex",
			"session_id":         sessHex,
			"audio_stream_index": 1,
		})
		if audRes.IsError || lastEndpoint != "/Sessions/"+sessHex+"/Command" || lastBody["Name"] != "SetAudioStreamIndex" {
			t.Errorf("SetAudioStreamIndex = %s body=%v", resultText(t, audRes), lastBody)
		}
		subRes := callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":                "SetSubtitleStreamIndex",
			"session_id":            sessHex,
			"subtitle_stream_index": -1,
		})
		subOut := structured[jf.PlaybackCommandOutput](t, subRes)
		if !strings.Contains(subOut.Summary, "subtitles off") {
			t.Errorf("SetSubtitleStreamIndex -1 summary = %q", subOut.Summary)
		}
		bitRes := callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":                "SetMaxStreamingBitrate",
			"session_id":            sessHex,
			"max_streaming_bitrate": 8000000,
		})
		if bitRes.IsError || lastBody["Name"] != "SetMaxStreamingBitrate" {
			t.Errorf("SetMaxStreamingBitrate = %s body=%v", resultText(t, bitRes), lastBody)
		}

		// SendMessage with header and timeout_ms.
		msgRes := callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":     "SendMessage",
			"session_id": sessHex,
			"message":    "Lights out soon",
			"header":     "Bedtime",
			"timeout_ms": 10000,
		})
		if msgRes.IsError || lastBody["Header"] != "Bedtime" || lastBody["TimeoutMs"] != int64(10000) {
			t.Errorf("SendMessage header/timeout = %s body=%v", resultText(t, msgRes), lastBody)
		}

		// Seek with human-readable position="1:05:30" and relative offset_seconds=-120 (from 600s -> 480s = 0:08:00).
		seekClock := structured[jf.PlaybackCommandOutput](t, callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":     "Seek",
			"session_id": sessHex,
			"position":   "1:05:30",
		}))
		if seekClock.Position != "1:05:30" || *seekClock.SeekTicks != int64(3930*jf.TicksPerSecond) {
			t.Errorf("Seek clock = %+v", seekClock)
		}
		seekRel := structured[jf.PlaybackCommandOutput](t, callTool(t, mc, "", "jellyfin_playback", map[string]any{
			"action":         "Seek",
			"session_id":     sessHex,
			"offset_seconds": -120,
		}))
		if seekRel.Position != "0:08:00" || *seekRel.SeekTicks != int64(480*jf.TicksPerSecond) {
			t.Errorf("Seek offset_seconds = %+v", seekRel)
		}

		// PlayNow enforces batch size cap of 50 item_ids before making session/item API calls.
		tooMany := make([]any, 51)
		for i := range tooMany {
			tooMany[i] = strconv.Itoa(i + 1)
		}
		apiCalls := 0
		capMC := &mockClient{
			getFunc: func(context.Context, string, url.Values, any) error {
				apiCalls++
				return nil
			},
		}
		capRes := callTool(t, capMC, "", "jellyfin_playback", map[string]any{
			"action":     "PlayNow",
			"session_id": sessHex,
			"item_ids":   tooMany,
		})
		if !capRes.IsError || !strings.Contains(resultText(t, capRes), "maximum 50") || apiCalls != 0 {
			t.Errorf("playback PlayNow >50 cap = %s (apiCalls=%d)", resultText(t, capRes), apiCalls)
		}
	})
}
