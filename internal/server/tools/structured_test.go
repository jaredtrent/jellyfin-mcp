package tools_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// typedCall is one action of a typed tool with the arguments it takes, the
// keys its structured result carries when the server has nothing to list,
// and the keys it may carry besides those. Keys of the tool's output struct
// that are in neither set must be absent from the result.
type typedCall struct {
	tool string
	args map[string]any
	// want maps each key that an empty result must carry to its decoded
	// JSON value: []any{} for a list and float64(0) for a count.
	want map[string]any
	// also names keys an empty result may carry without being checked.
	also []string
}

// typedCalls covers actions across the 16 typed tools.
var typedCalls = []typedCall{
	{tool: "jellyfin_libraries", want: map[string]any{"count": float64(0), "libraries": []any{}}},
	{tool: "jellyfin_search", args: map[string]any{"query": "Test"}, want: emptyPage()},
	{tool: "jellyfin_browse", args: map[string]any{}, want: emptyPage()},
	{tool: "jellyfin_browse", args: map[string]any{"min_date_created": "2020-01-01"}, want: emptyPage()},
	{tool: "jellyfin_browse", args: map[string]any{"sort_by": "DatePlayed"}, want: emptyPage()},
	{tool: "jellyfin_browse", args: map[string]any{"type": "Episode", "group_by_series": true}, want: emptyPage()},
	{tool: "jellyfin_get_item", args: map[string]any{"item_id": "item-1"}, want: map[string]any{"id": "item-1"}},
	{tool: "jellyfin_recommendations", args: map[string]any{"action": "next_up"}, want: map[string]any{"items": []any{}, "total_count": float64(0)}},
	{tool: "jellyfin_recommendations", args: map[string]any{"action": "resume"}, want: map[string]any{"items": []any{}, "total_count": float64(0)}},
	{tool: "jellyfin_recommendations", args: map[string]any{"action": "suggestions"}, want: map[string]any{"items": []any{}, "total_count": float64(0)}},
	{tool: "jellyfin_recommendations", args: map[string]any{"action": "latest"}, want: map[string]any{"items": []any{}}},
	{tool: "jellyfin_recommendations", args: map[string]any{"action": "similar", "item_id": "00000000000000000000000000000001"}, want: map[string]any{"items": []any{}, "total_count": float64(0)}},
	{tool: "jellyfin_recommendations", args: map[string]any{"action": "movie_recs"}, want: map[string]any{"categories": []any{}}},
	{tool: "jellyfin_recommendations", args: map[string]any{"action": "upcoming"}, want: map[string]any{"items": []any{}, "total_count": float64(0)}},
	{tool: "jellyfin_recommendations", args: map[string]any{"action": "recently_played"}, want: map[string]any{"items": []any{}, "total_count": float64(0)}},
	{tool: "jellyfin_analytics", args: map[string]any{"action": "library_stats"}, want: map[string]any{"stats": []any{}}},
	{tool: "jellyfin_analytics", args: map[string]any{"action": "library_size"}, want: map[string]any{"by_type": []any{}, "total_size_mb": float64(0), "total_size_gb": float64(0), "total_size_tb": float64(0), "total_size_tib": float64(0)}},
	{tool: "jellyfin_analytics", args: map[string]any{"action": "size_report"}, want: map[string]any{"size_report": []any{}, "size_report_type": "Series"}},
	{tool: "jellyfin_analytics", args: map[string]any{"action": "codec_report"}, want: map[string]any{"codec_report": map[string]any{
		"item_type": "Movie", "total_items": float64(0), "total_media_sources": float64(0),
		"total_video_streams": float64(0), "total_audio_streams": float64(0),
		"video_codecs": map[string]any{}, "audio_codecs": map[string]any{}, "containers": map[string]any{},
		"resolutions": map[string]any{}, "video_ranges": map[string]any{}, "bit_depths": map[string]any{},
	}}},
	{tool: "jellyfin_analytics", args: map[string]any{"action": "never_played"}, want: map[string]any{"items": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_analytics", args: map[string]any{"action": "recently_added"}, want: map[string]any{"items": []any{}, "total_count": float64(0), "shown": float64(0), "days": float64(30)}, also: []string{"window_start"}},
	{tool: "jellyfin_analytics", args: map[string]any{"action": "duplicate_check"}, want: map[string]any{"duplicates": []any{}, "merged_versions": []any{}, "total_groups": float64(0)}},
	{tool: "jellyfin_playback_stats", args: map[string]any{"action": "playback_history"}, want: map[string]any{"history": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_playback_stats", args: map[string]any{"action": "played_status", "item_id": "item-1"}, want: map[string]any{"users": []any{}}, also: []string{"item_summary"}},
	{tool: "jellyfin_playback_stats", args: map[string]any{"action": "most_played"}, want: map[string]any{"most_played": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_playback_stats", args: map[string]any{"action": "unwatched_by_all"}, want: map[string]any{"unwatched": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_tv_shows", args: map[string]any{"action": "seasons", "series_id": "00000000000000000000000000000001"}, want: map[string]any{"seasons": []any{}, "total_count": float64(0), "shown": float64(0)}, also: []string{"series"}},
	{tool: "jellyfin_tv_shows", args: map[string]any{"action": "episodes", "series_id": "00000000000000000000000000000001", "season_number": 1}, want: map[string]any{"episodes": []any{}, "total_count": float64(0), "shown": float64(0)}, also: []string{"series"}},
	{tool: "jellyfin_tv_shows", args: map[string]any{"action": "next_up"}, want: map[string]any{"next_up": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_music", args: map[string]any{"action": "artists"}, want: map[string]any{"action": "artists", "artists": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_music", args: map[string]any{"action": "album_artists"}, want: map[string]any{"action": "album_artists", "artists": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_music", args: map[string]any{"action": "genres"}, want: map[string]any{"action": "genres", "genres": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_music", args: map[string]any{"action": "instant_mix", "item_id": "00000000000000000000000000000002"}, want: map[string]any{"action": "instant_mix", "mix_tracks": []any{}, "shown": float64(0), "total_duration": "0:00"}},
	{tool: "jellyfin_sessions", args: map[string]any{"action": "list"}, want: map[string]any{"sessions": []any{}}},
	{tool: "jellyfin_sessions", args: map[string]any{"action": "resume"}, want: map[string]any{"resume": []any{}}},
	{tool: "jellyfin_item_extras", args: map[string]any{"action": "playback_info", "item_id": "item-1"}, want: map[string]any{"sources": []any{}, "client_profile_evaluated": false, "transcode_reasons_evaluated": false}, also: []string{"evaluated_for_user", "evaluated_for_user_id", "scope_note", "transcode_reasons"}},
	{tool: "jellyfin_item_extras", args: map[string]any{"action": "special_features", "item_id": "item-1"}, want: map[string]any{"items": []any{}}, also: []string{"evaluated_for_user", "evaluated_for_user_id"}},
	{tool: "jellyfin_item_extras", args: map[string]any{"action": "theme_songs", "item_id": "item-1"}, want: map[string]any{"items": []any{}}, also: []string{"evaluated_for_user", "evaluated_for_user_id"}},
	{tool: "jellyfin_item_extras", args: map[string]any{"action": "theme_videos", "item_id": "item-1"}, want: map[string]any{"items": []any{}}, also: []string{"evaluated_for_user", "evaluated_for_user_id"}},
	{tool: "jellyfin_item_extras", args: map[string]any{"action": "local_trailers", "item_id": "item-1"}, want: map[string]any{"local_count": float64(0), "remote_count": float64(0), "local_trailers": []any{}, "remote_trailers": []any{}}, also: []string{"evaluated_for_user", "evaluated_for_user_id", "note"}},
	{tool: "jellyfin_item_extras", args: map[string]any{"action": "segments", "item_id": "item-1"}, want: map[string]any{"segments": []any{}}},
	{tool: "jellyfin_item_extras", args: map[string]any{"action": "download_link", "item_id": "item-1"}, want: map[string]any{"name": "Test Item", "type": "Movie"}, also: []string{"evaluated_for_user", "evaluated_for_user_id", "web_page", "note"}},
	{tool: "jellyfin_live_tv", args: map[string]any{"action": "channels"}, want: map[string]any{"channels": []any{}, "total_count": float64(0), "shown": float64(0)}, also: []string{"evaluated_for_user"}},
	{tool: "jellyfin_live_tv", args: map[string]any{"action": "programs"}, want: map[string]any{"programs": []any{}, "total_count": float64(0), "shown": float64(0)}, also: []string{"evaluated_for_user"}},
	{tool: "jellyfin_live_tv", args: map[string]any{"action": "recommended"}, want: map[string]any{"programs": []any{}, "total_count": float64(0), "shown": float64(0)}, also: []string{"evaluated_for_user"}},
	{tool: "jellyfin_live_tv", args: map[string]any{"action": "recordings"}, want: map[string]any{"recordings": []any{}, "total_count": float64(0), "shown": float64(0)}, also: []string{"evaluated_for_user"}},
	{tool: "jellyfin_live_tv", args: map[string]any{"action": "recording_folders"}, want: map[string]any{"recording_folders": []any{}, "total_count": float64(0), "shown": float64(0)}, also: []string{"evaluated_for_user"}},
	{tool: "jellyfin_live_tv", args: map[string]any{"action": "timers"}, want: map[string]any{"timers": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_live_tv", args: map[string]any{"action": "series_timers"}, want: map[string]any{"series_timers": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_images", args: map[string]any{"action": "list", "item_id": "item-1"}, want: map[string]any{"action": "list", "item_id": "item-1", "slots": []any{}, "returned_count": float64(0), "total_record_count": float64(0)}},
	{tool: "jellyfin_images", args: map[string]any{"action": "remote_providers", "item_id": "item-1"}, want: map[string]any{"action": "remote_providers", "item_id": "item-1", "provider_details": []any{}, "returned_count": float64(0)}},
	{tool: "jellyfin_images", args: map[string]any{"action": "remote_list", "item_id": "item-1"}, want: map[string]any{"action": "remote_list", "item_id": "item-1", "type": "all", "include_all_languages": false, "start_index": float64(0), "returned_count": float64(0), "total_record_count": float64(0), "images": []any{}}, also: []string{"language_scope"}},
	{tool: "jellyfin_playlists", args: map[string]any{"action": "list"}, want: map[string]any{"action": "list", "playlists": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_playlists", args: map[string]any{"action": "get", "playlist_id": "00000000000000000000000000000003"}, want: map[string]any{"action": "get", "playlist_id": "00000000000000000000000000000003", "playlist_name": "Test Playlist", "items": []any{}, "total_count": float64(0), "shown": float64(0), "total_runtime": "0s"}},
	{tool: "jellyfin_system_info", args: map[string]any{"action": "info"}, want: map[string]any{"action": "info", "server_name": "Test Server", "version": "12.4.0", "id": "srv-1", "startup_wizard_completed": true, "has_pending_restart": false}, also: []string{"scope_note"}},
	{tool: "jellyfin_system_info", args: map[string]any{"action": "whoami"}, want: map[string]any{"action": "whoami"}, also: []string{"whoami"}},
	{tool: "jellyfin_system_info", args: map[string]any{"action": "ping"}, want: map[string]any{"action": "ping"}, also: []string{"message"}},
	{tool: "jellyfin_system_info", args: map[string]any{"action": "storage"}, want: map[string]any{"action": "storage", "storage_mounts": []any{}}},
	{tool: "jellyfin_system_info", args: map[string]any{"action": "activity_log"}, want: map[string]any{"action": "activity_log", "activity_entries": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_system_info", args: map[string]any{"action": "logs", "log_type": "ffmpeg"}, want: map[string]any{"action": "logs", "log_files": []any{}, "total_count": float64(0), "shown": float64(0)}},
	{tool: "jellyfin_system_info", args: map[string]any{"action": "log_file", "name": "log_20260305.log"}, want: map[string]any{"action": "log_file", "total_count": float64(0), "shown": float64(0)}, also: []string{"message"}},
	{tool: "jellyfin_system_info", args: map[string]any{"action": "health_check"}, want: map[string]any{"action": "health_check", "status": "warnings"}, also: []string{"server", "storage", "tasks", "plugins", "recent_log_issues", "backups"}},
}

// emptyPage is what an empty jellyfin_search or jellyfin_browse result
// carries.
func emptyPage() map[string]any {
	return map[string]any{"total_count": float64(0), "shown": float64(0), "items": []any{}}
}

// outputKeys lists, per tool, every key of the output struct that is
// omitted when unset, so a test can assert the other actions' keys are
// absent. Notes are guidance, not facts, so they are never asserted absent.
var outputKeys = map[string][]string{
	"jellyfin_libraries":       {"user", "count", "libraries"},
	"jellyfin_search":          {"total_count", "total_is_lower_bound", "shown", "next_start_index", "undated_count", "items"},
	"jellyfin_browse":          {"total_count", "total_is_lower_bound", "shown", "next_start_index", "undated_count", "items"},
	"jellyfin_recommendations": {"items", "categories", "total_count", "next_start_index"},
	"jellyfin_analytics": {
		"stats", "unread_types", "total_size_gb", "total_size_tb", "total_size_tib", "total_size_mb", "total_runtime_hours", "by_type", "size_report_type", "size_report", "codec_report",
		"items", "total_count", "total_is_lower_bound", "shown", "days", "window_start", "undated_count", "total_groups", "duplicates", "merged_versions",
	},
	"jellyfin_playback_stats": {"history", "item_summary", "users", "most_played", "unwatched", "total_count", "shown"},
	"jellyfin_tv_shows":       {"seasons", "episodes", "next_up", "total_count", "shown", "next_start_index", "series"},
	"jellyfin_music": {
		"action", "user", "library", "total_count", "shown", "next_start_index",
		"total_duration", "distinct_artists", "artists", "genres", "mix_tracks",
	},
	"jellyfin_sessions": {"sessions", "resume"},
	"jellyfin_item_extras": {
		"evaluated_for_user", "evaluated_for_user_id", "client_profile_evaluated", "transcode_reasons_evaluated",
		"transcode_reasons", "scope_note", "sources", "items", "owner_id", "local_count", "remote_count",
		"local_trailers", "remote_trailers", "segments", "name", "type", "web_page", "can_download",
		"version_count", "versions", "file_path", "file_size_bytes", "file_size", "version_note", "note",
	},
	"jellyfin_live_tv": {
		"status", "evaluated_for_user", "total_count", "shown", "next_start_index", "channels", "channel",
		"programs", "program", "guide_info", "service_info", "tuners_config", "recordings", "recording",
		"recording_folders", "timers", "timer", "series_timers", "series_timer", "message",
	},
	"jellyfin_images": {
		"action", "status", "item_id", "image_type", "type", "slot_index", "new_index", "url", "mime_type",
		"size_bytes", "include_all_languages", "language_scope", "start_index", "returned_count",
		"total_record_count", "next_start_index", "paging_note", "provider_filter", "providers",
		"provider_details", "languages_in_page", "slots", "images", "message", "note",
	},
	"jellyfin_playlists": {
		"action", "status", "playlist_id", "playlist_name", "user", "total_count", "shown",
		"next_start_index", "total_runtime", "playlists", "items", "message",
	},
	"jellyfin_system_info": {
		"action", "server_name", "version", "id", "startup_wizard_completed", "has_pending_restart",
		"scope_note", "server_utc_time", "is_shutting_down", "completed_installations", "local_address",
		"package_name", "status", "server", "storage", "tasks", "plugins", "recent_log_issues",
		"logs", "backups", "whoami", "storage_mounts", "activity_entries", "log_files",
		"total_count", "shown", "next_start_index", "message",
	},
}

// bareItemRoute matches GET /Items/{id}, and not the /Items routes that list
// items, such as /Items/Latest.
var bareItemRoute = regexp.MustCompile(`^/Items/item-[^/]+$`)

// fixtureItem is a raw item that satisfies every typed tool: it is inside a
// recent date window, has a season number, belongs to a series, and carries
// a media source with video and audio streams.
func fixtureItem(id string) map[string]any {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.0000000Z")
	return map[string]any{
		"Id": id, "Name": "Test Item", "Type": "Movie", "ProductionYear": 2001, "Overview": "An overview.",
		"IndexNumber": 1, "ChildCount": 3, "DateCreated": now, "PremiereDate": "2001-02-03T00:00:00.0000000Z",
		"SeriesId": "series-1", "SeriesName": "Test Series", "Path": "/media/" + id + ".mkv",
		"UserData": map[string]any{"Played": true, "PlayedPercentage": 40.0, "LastPlayedDate": now, "PlayCount": 1, "UnplayedItemCount": 1},
		"MediaSources": []map[string]any{{
			"Size": 1_000_000_000, "Container": "mkv",
			"MediaStreams": []map[string]any{
				{"Type": "Video", "Codec": "hevc", "Width": 1920, "Height": 1080, "BitDepth": 10, "VideoRange": "HDR", "VideoRangeType": "HDR10"},
				{"Type": "Audio", "Codec": "aac", "Channels": 2, "Language": "eng"},
			},
		}},
	}
}

// fixtureClient answers every endpoint the typed tools call. With populated
// set, each list holds two items and each object is a full item; otherwise
// every list is empty, except that the season lookup of jellyfin_tv_shows
// episodes finds its season so the episode list can be empty, and the one
// user is disabled so played_status lists nobody.
func fixtureClient(populated bool) *mockClient {
	items := []map[string]any{}
	if populated {
		items = []map[string]any{fixtureItem("item-1"), fixtureItem("item-2")}
	}
	return &mockClient{getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
		switch {
		case endpoint == "/Sessions":
			sessions := []map[string]any{}
			if populated {
				sessions = append(sessions, map[string]any{"Id": "session-1", "UserName": "testuser", "Client": "Jellyfin Web", "DeviceName": "TV", "NowPlayingItem": fixtureItem("item-1"), "PlayState": map[string]any{"PositionTicks": 600000000}})
			}
			return jsonInto(sessions, dest)
		case endpoint == "/Users":
			user := map[string]any{"Id": "user-1", "Name": "User A"}
			if !populated {
				user["Policy"] = map[string]any{"IsDisabled": true}
			}
			return jsonInto([]map[string]any{user}, dest)
		case endpoint == "/Users/test-user-id":
			return jsonInto(map[string]any{"Id": "test-user-id", "Name": "testuser", "Policy": map[string]any{"IsAdministrator": true}}, dest)
		case endpoint == "/System/ActivityLog/Entries":
			entries := []map[string]any{}
			if populated {
				entries = append(entries,
					map[string]any{"Type": "VideoPlaybackStopped", "UserId": "test-user-id", "ItemId": "item-1"},
					map[string]any{"Type": "VideoPlaybackStopped", "UserId": "test-user-id", "ItemId": "item-2"},
				)
			}
			return jsonInto(map[string]any{"Items": entries, "TotalRecordCount": len(entries)}, dest)
		case endpoint == "/Library/VirtualFolders":
			libs := []map[string]any{}
			if populated {
				libs = append(libs, map[string]any{"Name": "Movies", "ItemId": "lib-1", "CollectionType": "movies", "Locations": []string{"/media/movies"}})
			}
			return jsonInto(libs, dest)
		case endpoint == "/UserViews":
			return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "lib-music", "Name": "Music", "CollectionType": "music"}}}, dest)
		case endpoint == "/Items/00000000000000000000000000000002":
			return jsonInto(map[string]any{"Id": "00000000000000000000000000000002", "Name": "Test Song", "Type": "Audio"}, dest)
		case endpoint == "/Items/00000000000000000000000000000003":
			return jsonInto(map[string]any{"Id": "00000000000000000000000000000003", "Name": "Test Playlist", "Type": "Playlist"}, dest)
		case endpoint == "/Playlists/00000000000000000000000000000003":
			return jsonInto(map[string]any{}, dest)
		case endpoint == "/System/Info":
			return jsonInto(map[string]any{"ServerName": "Test Server", "Version": "12.4.0", "Id": "srv-1", "StartupWizardCompleted": true, "HasPendingRestart": false}, dest)
		case endpoint == "/GetUtcTime":
			return jsonInto(map[string]any{}, dest)
		case endpoint == "/System/Info/Storage":
			return jsonInto(map[string]any{}, dest)
		case endpoint == "/ScheduledTasks", endpoint == "/Plugins", endpoint == "/Backup":
			return jsonInto([]map[string]any{}, dest)
		case endpoint == "/System/Logs":
			logs := []map[string]any{{"Name": "log_20260305.log", "DateModified": "2026-03-05T00:00:00Z", "Size": 64}}
			if populated {
				logs = append(logs, map[string]any{"Name": "FFmpeg.Transcode-1.log", "DateModified": "2026-03-05T00:00:00Z", "Size": 128})
			}
			return jsonInto(logs, dest)
		case endpoint == "/Movies/Recommendations":
			recs := []map[string]any{}
			if populated {
				recs = append(recs, map[string]any{"RecommendationType": "SimilarToRecentlyPlayed", "Items": items})
			}
			return jsonInto(recs, dest)
		case endpoint == "/Items/Latest", strings.HasSuffix(endpoint, "/SpecialFeatures"), strings.HasSuffix(endpoint, "/LocalTrailers"):
			return jsonInto(items, dest)
		case strings.HasSuffix(endpoint, "/Images"):
			imgs := []map[string]any{}
			if populated {
				imgs = append(imgs, map[string]any{"ImageType": "Primary", "ImageTag": "tag-1", "Width": 1000, "Height": 1500})
			}
			return jsonInto(imgs, dest)
		case strings.HasSuffix(endpoint, "/RemoteImages/Providers"):
			provs := []map[string]any{}
			if populated {
				provs = append(provs, map[string]any{"Name": "TheMovieDb", "SupportedImages": []string{"Primary"}})
			}
			return jsonInto(provs, dest)
		case strings.HasSuffix(endpoint, "/RemoteImages"):
			cands := []map[string]any{}
			if populated {
				cands = append(cands, map[string]any{"Url": "https://images.example.com/1.jpg", "ProviderName": "TheMovieDb", "Type": "Primary", "Language": "en", "Width": 1000, "Height": 1500})
			}
			return jsonInto(map[string]any{"Images": cands, "TotalRecordCount": len(cands), "Providers": []string{}}, dest)
		case strings.HasSuffix(endpoint, "/Collections"):
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		case bareItemRoute.MatchString(endpoint):
			if populated {
				return jsonInto(fixtureItem("item-1"), dest)
			}
			return jsonInto(map[string]any{"Id": "item-1", "Name": "Test Item", "Type": "Movie"}, dest)
		case !populated && params.Get("IncludeItemTypes") == "Season" && !strings.Contains(params.Get("Fields"), "LocationType"):
			// The season lookup of action episodes asks only for ChildCount;
			// action seasons asks for ChildCount,LocationType and gets an empty list.
			return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "season-1", "Name": "Season 1", "IndexNumber": 1}}, "TotalRecordCount": 1}, dest)
		default:
			return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
		}
	}, postFunc: func(_ context.Context, endpoint string, _ url.Values, _ any, dest any) error {
		if strings.HasSuffix(endpoint, "/PlaybackInfo") {
			sources := []any{}
			if populated {
				sources = []any{fixtureItem("item-1")["MediaSources"].([]map[string]any)[0]}
			}
			return jsonInto(map[string]any{"MediaSources": sources}, dest)
		}
		return jsonInto(map[string]any{}, dest)
	}, getRawFunc: func(_ context.Context, endpoint string, _ url.Values) (string, error) {
		if endpoint == "/System/Logs/Log" && populated {
			return "[2026-03-05 10:00:00.000 +00:00] [INF] [1] Main: Ready\n", nil
		}
		return "", nil
	}}
}

func (c typedCall) name() string {
	if c.args == nil {
		return c.tool
	}
	b, _ := json.Marshal(c.args)
	return fmt.Sprintf("%s %s", c.tool, b)
}

// A typed tool's text content is its structured content as JSON: the two say
// the same thing, and neither is empty.
func TestTypedTools_TextIsTheStructuredContent(t *testing.T) {
	for _, tc := range typedCalls {
		t.Run(tc.name(), func(t *testing.T) {
			result := callTool(t, fixtureClient(true), "", tc.tool, tc.args)
			if result.IsError {
				t.Fatalf("unexpected error: %s", resultText(t, result))
			}
			if result.StructuredContent == nil {
				t.Fatal("result has no structured content")
			}
			text := resultText(t, result)
			if !strings.HasPrefix(text, "{") {
				t.Errorf("text does not start with an object: %s", text)
			}
			var fromText, fromStructured any
			if err := json.Unmarshal([]byte(text), &fromText); err != nil {
				t.Fatalf("text is not JSON: %v: %s", err, text)
			}
			if err := jsonInto(result.StructuredContent, &fromStructured); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(fromText, fromStructured) {
				t.Errorf("text and structured content differ:\ntext: %s\nstructured: %v", text, result.StructuredContent)
			}
			if obj, ok := fromStructured.(map[string]any); !ok || len(obj) == 0 {
				t.Errorf("structured content is not a non-empty object: %v", fromStructured)
			}
		})
	}
}

// When the server has nothing to list, a typed tool's result still carries
// the action's own lists and counts, as empty and zero, and none of the
// other actions' keys.
func TestTypedTools_EmptySuccessCarriesTheActionsKeys(t *testing.T) {
	for _, tc := range typedCalls {
		t.Run(tc.name(), func(t *testing.T) {
			out := structured[map[string]any](t, callTool(t, fixtureClient(false), "", tc.tool, tc.args))
			for key, want := range tc.want {
				got, ok := out[key]
				if !ok {
					t.Errorf("%s is absent, want %v: %v", key, want, out)
					continue
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %#v, want %#v", key, got, want)
				}
			}
			for _, key := range outputKeys[tc.tool] {
				if _, wanted := tc.want[key]; wanted || slices.Contains(tc.also, key) {
					continue
				}
				if got, present := out[key]; present {
					t.Errorf("%s = %v, want absent: it belongs to another action", key, got)
				}
			}
		})
	}
}

func assertIdenticalNonEmptyStructuredResult(t *testing.T, label string, result *mcp.CallToolResult) map[string]any {
	t.Helper()
	if result.IsError {
		t.Fatalf("%s: unexpected error: %s", label, resultText(t, result))
	}
	if result.StructuredContent == nil {
		t.Fatalf("%s: StructuredContent is nil", label)
	}
	text := resultText(t, result)
	var fromText, fromStructured any
	if err := json.Unmarshal([]byte(text), &fromText); err != nil {
		t.Fatalf("%s: Content[0].Text is not valid JSON: %v\n%s", label, err, text)
	}
	if err := jsonInto(result.StructuredContent, &fromStructured); err != nil {
		t.Fatalf("%s: StructuredContent decode failed: %v", label, err)
	}
	if !reflect.DeepEqual(fromText, fromStructured) {
		t.Errorf("%s: Content[0].Text and StructuredContent differ:\ntext: %s\nstructured: %v", label, text, result.StructuredContent)
	}
	obj, ok := fromStructured.(map[string]any)
	if !ok || len(obj) == 0 {
		t.Fatalf("%s: StructuredContent is empty or not an object: %v", label, fromStructured)
	}
	return obj
}

func TestTypedTools_WriteActionsDryRunAndConfirmationGates(t *testing.T) {
	const (
		plID   = "00000000000000000000000000000010"
		itemA  = "00000000000000000000000000000011"
		itemB  = "00000000000000000000000000000012"
		userB  = "00000000000000000000000000000022"
		recID  = "00000000000000000000000000000030"
		timID  = "00000000000000000000000000000031"
		stimID = "00000000000000000000000000000032"
		progID = "00000000000000000000000000000033"
	)

	// Minimal 1x1 PNG for jellyfin_images upload.
	pngB64 := base64.StdEncoding.EncodeToString([]byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
	})

	isPublic := true
	sharedUsers := []map[string]any{{"UserId": userB, "CanEdit": true}}
	resetPlaylistEntries := func() []map[string]any {
		return []map[string]any{
			{"Id": itemA, "PlaylistItemId": itemA, "Name": "Song A", "Type": "Audio"},
			{"Id": itemB, "PlaylistItemId": itemB, "Name": "Song B", "Type": "Audio"},
			{"Id": itemA, "PlaylistItemId": itemA, "Name": "Song A", "Type": "Audio"},
		}
	}
	playlistEntries := resetPlaylistEntries()
	mc := &mockClient{
		serverVersion: "12.4.0",
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Items" && params.Get("Ids") != "":
				return jsonInto(map[string]any{
					"Items":            []map[string]any{{"Id": itemA, "Name": "Song A", "Type": "Audio"}},
					"TotalRecordCount": 1,
				}, dest)
			case endpoint == "/Users":
				return jsonInto([]map[string]any{
					{"Id": "test-user-id", "Name": "admin", "Policy": map[string]any{"IsAdministrator": true}},
					{"Id": userB, "Name": "Bob", "Policy": map[string]any{"IsAdministrator": false}},
				}, dest)
			case endpoint == "/Playlists/"+plID:
				return jsonInto(map[string]any{"OpenAccess": isPublic, "Shares": sharedUsers}, dest)
			case endpoint == "/Playlists/"+plID+"/Users":
				return jsonInto(sharedUsers, dest)
			case endpoint == "/Playlists/"+plID+"/Items":
				return jsonInto(map[string]any{
					"Items":            playlistEntries,
					"TotalRecordCount": len(playlistEntries),
				}, dest)
			case endpoint == "/Items/"+plID:
				return jsonInto(map[string]any{"Id": plID, "Name": "Road Trip", "Type": "Playlist"}, dest)
			case endpoint == "/Items/"+itemA:
				return jsonInto(map[string]any{"Id": itemA, "Name": "Song A", "Type": "Audio"}, dest)
			case endpoint == "/Items/"+itemB:
				return jsonInto(map[string]any{"Id": itemB, "Name": "Song B", "Type": "Audio"}, dest)
			case endpoint == "/Items/"+itemA+"/Images":
				return jsonInto([]map[string]any{
					{"ImageType": "Backdrop", "ImageIndex": 0, "Width": 1920, "Height": 1080},
					{"ImageType": "Backdrop", "ImageIndex": 1, "Width": 1920, "Height": 1080},
				}, dest)
			case endpoint == "/LiveTv/Recordings/"+recID:
				return jsonInto(map[string]any{"Id": recID, "Name": "Evening News", "Status": "Completed"}, dest)
			case endpoint == "/LiveTv/Timers/Defaults":
				return jsonInto(map[string]any{"ProgramId": progID, "ChannelId": "ch-1", "Name": "Evening News", "StartDate": "2026-05-01T18:00:00Z", "EndDate": "2026-05-01T19:00:00Z"}, dest)
			case endpoint == "/LiveTv/Timers/"+timID:
				return jsonInto(map[string]any{"Id": timID, "Name": "Evening News", "ChannelId": "ch-1", "Priority": 0, "Status": "New"}, dest)
			case endpoint == "/LiveTv/Timers":
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": timID, "ProgramId": progID, "Name": "Evening News"}}, "TotalRecordCount": 1}, dest)
			case endpoint == "/LiveTv/SeriesTimers/"+stimID:
				return jsonInto(map[string]any{"Id": stimID, "Name": "Daily News", "ChannelId": "ch-1", "Priority": 0, "RecordNewOnly": false}, dest)
			case endpoint == "/LiveTv/SeriesTimers":
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": stimID, "ProgramId": progID, "Name": "Daily News"}}, "TotalRecordCount": 1}, dest)
			case endpoint == "/Sessions":
				return jsonInto([]map[string]any{{
					"Id": "sess-bob", "UserId": userB, "UserName": "Bob", "Client": "Jellyfin TV", "DeviceName": "Living Room TV",
					"NowPlayingItem": map[string]any{"Id": itemA, "Name": "Song A", "Type": "Audio"},
					"Capabilities":   map[string]any{"SupportsMediaControl": true, "SupportedCommands": []string{"DisplayMessage"}},
				}}, dest)
			}
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
		postFunc: func(_ context.Context, endpoint string, _ url.Values, _ any, dest any) error {
			if endpoint == "/Playlists" {
				return jsonInto(map[string]any{"Id": plID}, dest)
			}
			return jsonInto(map[string]any{}, dest)
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, _ any) error {
			switch {
			case endpoint == "/Playlists/"+plID+"/Items":
				if ids := params.Get("ids"); ids != "" {
					for id := range strings.SplitSeq(ids, ",") {
						name := "Song A"
						if id == itemB {
							name = "Song B"
						}
						playlistEntries = append(playlistEntries, map[string]any{
							"Id":             id,
							"PlaylistItemId": id,
							"Name":           name,
							"Type":           "Audio",
						})
					}
				}
			case strings.HasPrefix(endpoint, "/Playlists/"+plID+"/Items/") && strings.Contains(endpoint, "/Move/"):
				rest := strings.TrimPrefix(endpoint, "/Playlists/"+plID+"/Items/")
				entryID, idxStr, _ := strings.Cut(rest, "/Move/")
				toIdx, _ := strconv.Atoi(idxStr)
				fromIdx := slices.IndexFunc(playlistEntries, func(m map[string]any) bool {
					return m["PlaylistItemId"] == entryID
				})
				if fromIdx >= 0 && toIdx >= 0 && toIdx < len(playlistEntries) {
					moved := playlistEntries[fromIdx]
					without := slices.Delete(slices.Clone(playlistEntries), fromIdx, fromIdx+1)
					playlistEntries = slices.Insert(without, toIdx, moved)
				}
			}
			return nil
		},
		postRawFunc: func(context.Context, string, url.Values, io.Reader, int64, string) error { return nil },
		delFunc: func(_ context.Context, endpoint string, params url.Values) error {
			if endpoint == "/Playlists/"+plID+"/Items" {
				drop := map[string]bool{}
				for eid := range strings.SplitSeq(params.Get("entryIds"), ",") {
					drop[eid] = true
				}
				kept := make([]map[string]any, 0, len(playlistEntries))
				for _, e := range playlistEntries {
					if !drop[e["PlaylistItemId"].(string)] {
						kept = append(kept, e)
					}
				}
				playlistEntries = kept
			}
			return nil
		},
	}

	// Non-elicitation client exercises CONFIRMATION REQUIRED preview paths as well as confirm=true writes.
	cs := newClientSession(t, mc, "", nil, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})

	directWriteCalls := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"playlists create", "jellyfin_playlists", map[string]any{"action": "create", "name": "New Mix", "item_ids": []string{itemA}}},
		{"playlists update rename", "jellyfin_playlists", map[string]any{"action": "update", "playlist_id": plID, "name": "Renamed Mix"}},
		{"playlists share", "jellyfin_playlists", map[string]any{"action": "share", "playlist_id": plID, "user_id": userB}},
		{"playlists add_items", "jellyfin_playlists", map[string]any{"action": "add_items", "playlist_id": plID, "item_ids": []string{itemB}}},
		{"playlists move_item dry_run", "jellyfin_playlists", map[string]any{"action": "move_item", "playlist_id": plID, "entry_id": itemB, "new_index": 0, "dry_run": true}},
		{"playlists move_item noop", "jellyfin_playlists", map[string]any{"action": "move_item", "playlist_id": plID, "entry_id": itemB, "new_index": 1}},
		{"playlists deduplicate dry_run", "jellyfin_playlists", map[string]any{"action": "deduplicate", "playlist_id": plID, "dry_run": true}},
		{"playlists remove_items dry_run", "jellyfin_playlists", map[string]any{"action": "remove_items", "playlist_id": plID, "entry_ids": []string{itemB}, "dry_run": true}},
		{"livetv create_timer", "jellyfin_live_tv", map[string]any{"action": "create_timer", "program_id": progID}},
		{"livetv create_series_timer", "jellyfin_live_tv", map[string]any{"action": "create_series_timer", "program_id": progID}},
		{"images upload", "jellyfin_images", map[string]any{"action": "upload", "item_id": itemA, "image_type": "Backdrop", "image_data": pngB64}},
		{"images remote_download", "jellyfin_images", map[string]any{"action": "remote_download", "item_id": itemA, "image_type": "Backdrop", "image_url": "https://images.example.com/art.jpg"}},
		{"images reorder", "jellyfin_images", map[string]any{"action": "reorder", "item_id": itemA, "image_type": "Backdrop", "image_index": 0, "new_index": 1}},
		{"playback cross-user PlayNow", "jellyfin_playback", map[string]any{"action": "PlayNow", "session_id": "sess-bob", "item_ids": []string{itemA}}},
		{"playback Pause", "jellyfin_playback", map[string]any{"action": "Pause", "session_id": "sess-bob"}},
		{"playback SendMessage", "jellyfin_playback", map[string]any{"action": "SendMessage", "session_id": "sess-bob", "message": "Dinner is ready"}},
	}
	for _, tc := range directWriteCalls {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Fatalf("%s CallTool error: %v", tc.name, err)
		}
		assertIdenticalNonEmptyStructuredResult(t, tc.name, res)
	}

	// Confirmation-gated actions: test 1) CONFIRMATION REQUIRED preview, 2) confirm=true execution, and 3) form decline.
	gatedCalls := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"playlists delete", "jellyfin_playlists", map[string]any{"action": "delete", "playlist_id": plID}},
		{"playlists update private", "jellyfin_playlists", map[string]any{"action": "update", "playlist_id": plID, "is_public": false}},
		{"playlists unshare", "jellyfin_playlists", map[string]any{"action": "unshare", "playlist_id": plID, "user_id": userB}},
		{"playlists remove_items", "jellyfin_playlists", map[string]any{"action": "remove_items", "playlist_id": plID, "entry_ids": []string{itemB}}},
		{"playlists move_item", "jellyfin_playlists", map[string]any{"action": "move_item", "playlist_id": plID, "entry_id": itemB, "new_index": 0}},
		{"playlists deduplicate", "jellyfin_playlists", map[string]any{"action": "deduplicate", "playlist_id": plID, "dry_run": false}},
		{"livetv delete_recording", "jellyfin_live_tv", map[string]any{"action": "delete_recording", "recording_id": recID}},
		{"livetv update_timer", "jellyfin_live_tv", map[string]any{"action": "update_timer", "timer_id": timID, "priority": 5}},
		{"livetv cancel_timer", "jellyfin_live_tv", map[string]any{"action": "cancel_timer", "timer_id": timID}},
		{"livetv update_series_timer", "jellyfin_live_tv", map[string]any{"action": "update_series_timer", "timer_id": stimID, "record_new_only": true}},
		{"livetv cancel_series_timer", "jellyfin_live_tv", map[string]any{"action": "cancel_series_timer", "timer_id": stimID}},
		{"images delete", "jellyfin_images", map[string]any{"action": "delete", "item_id": itemA, "image_type": "Backdrop", "image_index": 0}},
	}

	declineCS := newClientSession(t, mc, "", &mcp.ClientOptions{
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return &mcp.ElicitResult{Action: "decline"}, nil
		},
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})

	for _, tc := range gatedCalls {
		playlistEntries = resetPlaylistEntries()
		previewRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Fatalf("%s preview CallTool error: %v", tc.name, err)
		}
		previewObj := assertIdenticalNonEmptyStructuredResult(t, tc.name+" preview", previewRes)
		if previewObj["status"] != "confirmation_required" {
			t.Errorf("%s preview status = %v, want confirmation_required", tc.name, previewObj["status"])
		}

		confirmArgs := make(map[string]any, len(tc.args)+1)
		for k, v := range tc.args {
			confirmArgs[k] = v
		}
		confirmArgs["confirm"] = true
		execRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: confirmArgs})
		if err != nil {
			t.Fatalf("%s confirm=true CallTool error: %v", tc.name, err)
		}
		assertIdenticalNonEmptyStructuredResult(t, tc.name+" confirmed", execRes)

		playlistEntries = resetPlaylistEntries()
		declineRes, err := declineCS.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Fatalf("%s decline CallTool error: %v", tc.name, err)
		}
		declineObj := assertIdenticalNonEmptyStructuredResult(t, tc.name+" declined", declineRes)
		if declineObj["status"] != "declined" {
			t.Errorf("%s declined status = %v, want declined", tc.name, declineObj["status"])
		}
	}
}
