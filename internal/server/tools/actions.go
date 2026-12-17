package tools

import (
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// actionDef declares one action of a multi-action tool and whether read-only
// projections expose it. Keeping every multi-action tool's action list in one
// ToolActionSet prevents drift across the JSON Schema action enum, narrowed
// read-only/curator projections, handler mode guards, and default error text.
type actionDef struct {
	name     string
	readOnly bool
}

func roAct(name string) actionDef    { return actionDef{name: name, readOnly: true} }
func writeAct(name string) actionDef { return actionDef{name: name} }

// ToolActionSet is the single source of truth for a multi-action tool's
// supported actions, read-only subset, optional curator subset, and owning
// write toolset name.
type ToolActionSet struct {
	defs         []actionDef
	curateOrder  []string
	writeToolset string
}

func newActionSet(writeToolset string, defs ...actionDef) ToolActionSet {
	return ToolActionSet{defs: defs, writeToolset: writeToolset}
}

func (s ToolActionSet) Names() []string {
	out := make([]string, len(s.defs))
	for i, d := range s.defs {
		out[i] = d.name
	}
	return out
}

func (s ToolActionSet) AllEnum() []any {
	out := make([]any, len(s.defs))
	for i, d := range s.defs {
		out[i] = d.name
	}
	return out
}

func (s ToolActionSet) ReadOnlyNames() []string {
	out := make([]string, 0, len(s.defs))
	for _, d := range s.defs {
		if d.readOnly {
			out = append(out, d.name)
		}
	}
	return out
}

func (s ToolActionSet) ReadOnlyEnum() []any {
	var out []any
	for _, d := range s.defs {
		if d.readOnly {
			out = append(out, d.name)
		}
	}
	return out
}

func (s ToolActionSet) CurateEnum(includeRO bool) []any {
	out := make([]any, 0, len(s.curateOrder)+4)
	seen := make(map[string]bool, len(s.curateOrder)+4)
	for _, name := range s.curateOrder {
		out = append(out, name)
		seen[name] = true
	}
	if includeRO {
		for _, d := range s.defs {
			if d.readOnly && !seen[d.name] {
				out = append(out, d.name)
				seen[d.name] = true
			}
		}
	}
	return out
}

func (s ToolActionSet) Has(action string) bool {
	for _, d := range s.defs {
		if d.name == action {
			return true
		}
	}
	return false
}

func (s ToolActionSet) WriteToolset() string {
	return s.writeToolset
}

func (s ToolActionSet) InvalidActionErr(action string) *mcp.CallToolResult {
	return jf.ErrResult("Invalid action '%s'. Valid actions: %s", action, strings.Join(s.Names(), ", "))
}

func (s ToolActionSet) RequireReadOnly(action string) *mcp.CallToolResult {
	mode := "read-only mode (allowed read-only actions"
	if s.writeToolset != "" {
		mode = fmt.Sprintf("read-only mode; write actions require the %s toolset (allowed read-only actions", s.writeToolset)
	}
	return requireAllowedAction(action, s.ReadOnlyEnum(), mode)
}

func (s ToolActionSet) RequireCurate(action string, includeRO bool) *mcp.CallToolResult {
	return requireAllowedAction(action, s.CurateEnum(includeRO), "curator mode; folder administration and deletion actions require the admin-server toolset (allowed actions")
}

// MultiActionCatalogs maps every multi-action tool name to its canonical
// ToolActionSet.
var MultiActionCatalogs = map[string]ToolActionSet{
	"jellyfin_recommendations": newActionSet("",
		roAct("next_up"), roAct("resume"), roAct("suggestions"), roAct("latest"),
		roAct("similar"), roAct("movie_recs"), roAct("upcoming"), roAct("recently_played"),
	),
	"jellyfin_item_extras": newActionSet("",
		roAct("playback_info"), roAct("special_features"), roAct("theme_songs"),
		roAct("theme_videos"), roAct("local_trailers"), roAct("segments"), roAct("download_link"),
	),
	"jellyfin_tv_shows": newActionSet("",
		roAct("seasons"), roAct("episodes"), roAct("next_up"),
	),
	"jellyfin_music": newActionSet("",
		roAct("artists"), roAct("album_artists"), roAct("genres"), roAct("instant_mix"),
	),
	"jellyfin_analytics": newActionSet("",
		roAct("library_stats"), roAct("library_size"), roAct("size_report"), roAct("codec_report"),
		roAct("never_played"), roAct("recently_added"), roAct("duplicate_check"),
	),
	"jellyfin_playback_stats": newActionSet("",
		roAct("playback_history"), roAct("played_status"), roAct("most_played"), roAct("unwatched_by_all"),
	),
	"jellyfin_sessions": newActionSet("",
		roAct("list"), roAct("resume"),
	),
	"jellyfin_playback": newActionSet("control-playback",
		writeAct("PlayNow"), writeAct("PlayNext"), writeAct("PlayLast"), writeAct("PlayShuffle"), writeAct("PlayInstantMix"),
		writeAct("Pause"), writeAct("Unpause"), writeAct("PlayPause"), writeAct("Stop"),
		writeAct("NextTrack"), writeAct("PreviousTrack"), writeAct("Rewind"), writeAct("FastForward"), writeAct("Seek"),
		writeAct("Mute"), writeAct("Unmute"), writeAct("ToggleMute"), writeAct("SetVolume"), writeAct("VolumeUp"), writeAct("VolumeDown"),
		writeAct("SetAudioStreamIndex"), writeAct("SetSubtitleStreamIndex"), writeAct("SetMaxStreamingBitrate"),
		writeAct("SendMessage"), writeAct("GoHome"), writeAct("GoToSettings"), writeAct("ChannelUp"), writeAct("ChannelDown"), writeAct("DisplayContent"),
	),
	"jellyfin_user_data": newActionSet("my-media",
		writeAct("favorite"), writeAct("unfavorite"), writeAct("like"), writeAct("dislike"), writeAct("clear_rating"),
		writeAct("mark_played"), writeAct("mark_unplayed"), writeAct("rate"), roAct("get_user_data"), writeAct("set_user_data"),
	),
	"jellyfin_playlists": newActionSet("my-media",
		roAct("list"), writeAct("create"), roAct("get"), writeAct("update"), writeAct("share"), writeAct("unshare"),
		writeAct("add_items"), writeAct("remove_items"), writeAct("move_item"), writeAct("deduplicate"), writeAct("delete"),
	),
	"jellyfin_collections": newActionSet("manage-media",
		writeAct("create"), writeAct("add_items"), writeAct("remove_items"), writeAct("delete"), roAct("item_collections"),
	),
	"jellyfin_metadata": newActionSet("manage-media",
		roAct("search"), writeAct("apply"), writeAct("update"), writeAct("batch_update"), writeAct("content_type"),
		roAct("editor_info"), roAct("external_ids"), roAct("additional_parts"), writeAct("merge_versions"), writeAct("split_versions"),
	),
	"jellyfin_subtitles_lyrics": newActionSet("manage-media",
		roAct("search_subtitles"), roAct("preview_remote_subtitle"), roAct("get_subtitle"),
		writeAct("download_subtitle"), writeAct("delete_subtitle"), writeAct("batch_download_subtitles"), writeAct("upload_subtitle"),
		roAct("get_lyrics"), roAct("search_lyrics"), roAct("preview_remote_lyrics"),
		writeAct("download_lyrics"), writeAct("upload_lyrics"), writeAct("delete_lyrics"), roAct("fallback_fonts"),
	),
	"jellyfin_images": newActionSet("manage-media",
		roAct("list"), roAct("get_url"), roAct("get_image"), roAct("remote_list"), roAct("remote_providers"),
		writeAct("remote_download"), writeAct("upload"), writeAct("reorder"), writeAct("delete"),
	),
	"jellyfin_system_info": newActionSet("",
		roAct("whoami"), roAct("info"), roAct("storage"), roAct("activity_log"),
		roAct("ping"), roAct("logs"), roAct("log_file"), roAct("health_check"),
	),
	"jellyfin_users": newActionSet("admin-server",
		roAct("list"), roAct("get"), writeAct("create"), writeAct("rename"), writeAct("delete"),
		writeAct("update_policy"), writeAct("update_password"), writeAct("update_config"),
		roAct("qc_status"), writeAct("qc_initiate"), writeAct("qc_authorize"),
	),
	"jellyfin_library_manage": {
		writeToolset: "admin-server or manage-media",
		curateOrder:  []string{"list_folders", "scan", "refresh_item"},
		defs: []actionDef{
			writeAct("scan"), writeAct("refresh_item"), writeAct("delete_item"),
			roAct("list_folders"), roAct("available_options"),
			writeAct("add_folder"), writeAct("remove_folder"), writeAct("add_path"),
			writeAct("remove_path"), writeAct("rename_folder"), writeAct("update_options"),
			roAct("browse_drives"), roAct("browse_directory"),
		},
	},
	"jellyfin_plugins": newActionSet("admin-server",
		roAct("list"), writeAct("enable"), writeAct("disable"), writeAct("uninstall"),
		roAct("get_config"), writeAct("update_config"), roAct("list_packages"),
		writeAct("install"), writeAct("cancel_install"), roAct("list_repos"), writeAct("set_repos"),
	),
	"jellyfin_server": newActionSet("admin-server",
		roAct("get_config"), roAct("get_config_section"), writeAct("update_config_section"),
		roAct("list_backups"), roAct("backup_manifest"), writeAct("create_backup"), writeAct("restore_backup"),
		roAct("list_tasks"), roAct("get_task"), writeAct("start_task"), writeAct("stop_task"), writeAct("set_task_triggers"),
		writeAct("restart"), writeAct("shutdown"),
	),
	"jellyfin_devices": newActionSet("admin-server",
		roAct("list"), roAct("get"), writeAct("rename"), writeAct("delete"),
		roAct("api_keys"), writeAct("create_api_key"), writeAct("revoke_api_key"),
	),
	"jellyfin_live_tv": newActionSet("live-tv",
		roAct("channels"), roAct("channel"), roAct("programs"), roAct("program"), roAct("recommended"),
		roAct("guide_info"), roAct("info"), roAct("tuners"),
		roAct("recordings"), roAct("recording"), roAct("recording_folders"), writeAct("delete_recording"),
		roAct("timers"), roAct("timer"), writeAct("create_timer"), writeAct("update_timer"), writeAct("cancel_timer"),
		roAct("series_timers"), roAct("series_timer"), writeAct("create_series_timer"), writeAct("update_series_timer"), writeAct("cancel_series_timer"),
	),
}

// apiErr formats a Jellyfin API or transport failure with a uniform
// "Jellyfin API error:" prefix so agents receive one consistent failure signal
// across every tool and action.
func apiErr(op string, err error) *mcp.CallToolResult {
	op = strings.TrimSpace(op)
	if op == "" {
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	return jf.ErrResult("Jellyfin API error: Failed to %s: %v", op, err)
}

func apiErrWithHint(hint, op string, err error) *mcp.CallToolResult {
	op = strings.TrimSpace(op)
	if op == "" {
		return jf.ErrResultWithHint(hint, "Jellyfin API error: %v", err)
	}
	return jf.ErrResultWithHint(hint, "Jellyfin API error: Failed to %s: %v", op, err)
}

func apiWriteErr(failedOp string, err error, retryHint string, definiteSuffix ...string) *mcp.CallToolResult {
	prefix := strings.TrimSpace(failedOp)
	if !strings.HasPrefix(prefix, "Jellyfin API error:") {
		prefix = "Jellyfin API error: " + prefix
	}
	return jf.WriteErrResult(prefix, err, retryHint, definiteSuffix...)
}

// SortedMultiActionToolNames returns the sorted names of all multi-action tools.
func SortedMultiActionToolNames() []string {
	names := make([]string, 0, len(MultiActionCatalogs))
	for name := range MultiActionCatalogs {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
