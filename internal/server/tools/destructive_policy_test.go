package tools_test

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// destructiveCalls is one call for each action that --disable-destructive
// refuses, with the arguments that make it destructive.
var destructiveCalls = []struct {
	tool string
	args map[string]any
}{
	{"jellyfin_live_tv", map[string]any{"action": "delete_recording", "recording_id": "rec-1"}},
	{"jellyfin_live_tv", map[string]any{"action": "cancel_timer", "timer_id": "timer-1"}},
	{"jellyfin_live_tv", map[string]any{"action": "cancel_series_timer", "timer_id": "timer-1"}},
	{"jellyfin_live_tv", map[string]any{"action": "update_timer", "timer_id": "timer-1", "priority": 2}},
	{"jellyfin_live_tv", map[string]any{"action": "update_series_timer", "timer_id": "timer-1", "record_new_only": true}},
	{"jellyfin_collections", map[string]any{"action": "remove_items", "collection_id": "col-1", "item_ids": []string{"a"}}},
	{"jellyfin_collections", map[string]any{"action": "delete", "collection_id": "col-1"}},
	{"jellyfin_library_manage", map[string]any{"action": "delete_item", "item_id": "item-1"}},
	{"jellyfin_library_manage", map[string]any{"action": "refresh_item", "item_id": "item-1", "replace_all_metadata": true}},
	{"jellyfin_library_manage", map[string]any{"action": "refresh_item", "item_id": "item-1", "replace_all_images": true}},
	{"jellyfin_library_manage", map[string]any{"action": "remove_folder", "folder_name": "Library A"}},
	{"jellyfin_library_manage", map[string]any{"action": "remove_path", "folder_name": "Library A", "path": "/media/a"}},
	{"jellyfin_library_manage", map[string]any{"action": "rename_folder", "folder_name": "Library A", "new_name": "Library B"}},
	{"jellyfin_users", map[string]any{"action": "delete", "user_id": "user-1"}},
	{"jellyfin_users", map[string]any{"action": "rename", "user_id": "user-1", "new_name": "User B"}},
	{"jellyfin_users", map[string]any{"action": "update_policy", "user_id": "user-1", "is_admin": true}},
	{"jellyfin_users", map[string]any{"action": "update_password", "user_id": "user-1", "password": "placeholder-password"}},
	{"jellyfin_users", map[string]any{"action": "update_config", "user_id": "user-1", "config": map[string]any{}}},
	{"jellyfin_users", map[string]any{"action": "qc_authorize", "code": "123456"}},
	{"jellyfin_library_manage", map[string]any{"action": "update_options", "folder_name": "Library A", "library_options": map[string]any{}}},
	{"jellyfin_server", map[string]any{"action": "stop_task", "task_id": "task-1"}},
	{"jellyfin_server", map[string]any{"action": "set_task_triggers", "task_id": "task-1", "triggers": []any{}}},
	{"jellyfin_plugins", map[string]any{"action": "disable", "plugin_id": "plugin-1", "version": "1.0.0"}},
	{"jellyfin_plugins", map[string]any{"action": "uninstall", "plugin_id": "plugin-1", "version": "1.0.0"}},
	{"jellyfin_plugins", map[string]any{"action": "cancel_install", "package_name": "Sample Plugin"}},
	{"jellyfin_plugins", map[string]any{"action": "update_config", "plugin_id": "plugin-1", "config": map[string]any{}}},
	{"jellyfin_plugins", map[string]any{"action": "set_repos", "repos": []any{}}},
	{"jellyfin_server", map[string]any{"action": "update_config_section", "key": "encoding", "config": map[string]any{}}},
	{"jellyfin_server", map[string]any{"action": "restore_backup", "file_name": "jellyfin-backup-1.zip"}},
	{"jellyfin_devices", map[string]any{"action": "delete", "device_id": "device-1"}},
	{"jellyfin_devices", map[string]any{"action": "rename", "device_id": "device-1", "new_name": "Office TV"}},
	{"jellyfin_devices", map[string]any{"action": "create_api_key", "app_name": "Integration A"}},
	{"jellyfin_devices", map[string]any{"action": "revoke_api_key", "key": "key-1"}},
	{"jellyfin_subtitles_lyrics", map[string]any{"action": "delete_subtitle", "item_id": "item-1", "subtitle_index": 2}},
	{"jellyfin_subtitles_lyrics", map[string]any{"action": "delete_lyrics", "item_id": "item-1"}},
	{"jellyfin_images", map[string]any{"action": "delete", "item_id": "item-1", "image_type": "Backdrop", "image_index": 0}},
	{"jellyfin_server", map[string]any{"action": "restart"}},
	{"jellyfin_server", map[string]any{"action": "shutdown"}},
	{"jellyfin_metadata", map[string]any{"action": "apply", "item_id": "item-1", "provider_name": "Tmdb", "provider_id": "provider-1"}},
	{"jellyfin_metadata", map[string]any{"action": "content_type", "item_id": "item-1", "content_type": "musicvideos"}},
	{"jellyfin_metadata", map[string]any{"action": "update", "item_id": "item-1", "overview": "Updated overview."}},
	{"jellyfin_metadata", map[string]any{"action": "batch_update", "item_ids": []string{"item-1"}, "tags": []string{"Festival Pick"}, "dry_run": false}},
	{"jellyfin_metadata", map[string]any{"action": "merge_versions", "item_ids": []string{"a", "b"}}},
	{"jellyfin_metadata", map[string]any{"action": "split_versions", "item_id": "item-1"}},
	{"jellyfin_user_data", map[string]any{"action": "mark_unplayed", "item_id": "item-1"}},
	{"jellyfin_user_data", map[string]any{"action": "set_user_data", "item_id": "item-1", "played": false}},
	{"jellyfin_playlists", map[string]any{"action": "delete", "playlist_id": "playlist-1"}},
	{"jellyfin_playlists", map[string]any{"action": "remove_items", "playlist_id": "playlist-1", "item_ids": []string{"a"}}},
	{"jellyfin_playlists", map[string]any{"action": "deduplicate", "playlist_id": "playlist-1", "dry_run": false}},
	{"jellyfin_playlists", map[string]any{"action": "move_item", "playlist_id": "playlist-1", "item_id": "a", "new_index": 0}},
	{"jellyfin_playlists", map[string]any{"action": "unshare", "playlist_id": "playlist-1", "user_id": "user-2"}},
	{"jellyfin_playlists", map[string]any{"action": "update", "playlist_id": "playlist-1", "is_public": false}},
}

// Under --disable-destructive every destructive action is refused before it
// writes, even with confirm=true, while the tool's other actions keep working.
func TestDisableDestructive_RefusesEveryDestructiveAction(t *testing.T) {
	actions := destructiveCalls
	for _, a := range actions {
		t.Run(a.tool+"/"+a.args["action"].(string), func(t *testing.T) {
			writes := 0
			mc := &mockClient{
				disableDestructive: true,
				postFunc:           func(context.Context, string, url.Values, any, any) error { writes++; return nil },
				postNoContentFunc:  func(context.Context, string, url.Values, any) error { writes++; return nil },
				postRawFunc:        func(context.Context, string, url.Values, io.Reader, int64, string) error { writes++; return nil },
				delFunc:            func(context.Context, string, url.Values) error { writes++; return nil },
			}
			args := map[string]any{"confirm": true}
			for k, v := range a.args {
				args[k] = v
			}
			result := callTool(t, mc, "", a.tool, args)
			text := resultText(t, result)
			if !result.IsError || !strings.Contains(text, "--disable-destructive") {
				t.Errorf("got %s", text)
			}
			// The refusal names jellyfin-mcp and the refused call, so a model
			// doesn't blame Jellyfin's own configuration.
			if want := a.tool + " action '" + a.args["action"].(string) + "'"; !strings.Contains(text, "jellyfin-mcp refused "+want) {
				t.Errorf("refusal doesn't name %s: %s", want, text)
			}
			if writes != 0 {
				t.Errorf("%d write requests were sent", writes)
			}
		})
	}
}

func TestDisableDestructive_KeepsOtherActions(t *testing.T) {
	posts := 0
	mc := &mockClient{
		disableDestructive: true,
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto([]map[string]any{{"Id": "user-1", "Name": "User A"}}, dest)
		},
		postFunc: func(_ context.Context, _ string, _ url.Values, _ any, dest any) error {
			posts++
			return jsonInto(map[string]any{"Id": "user-2"}, dest)
		},
	}
	if result := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "list"}); result.IsError {
		t.Errorf("list: %s", resultText(t, result))
	}
	if result := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "create", "username": "User B"}); result.IsError || posts != 1 {
		t.Errorf("create: %s (posts %d)", resultText(t, result), posts)
	}
}

func TestDisableDestructive_RefusesPlaylistRemovals(t *testing.T) {
	p := newFakePlaylist(t, "a,a,b")
	mc := p.client()
	mc.disableDestructive = true
	result := callTool(t, mc, "", "jellyfin_playlists", map[string]any{"action": "deduplicate", "playlist_id": "playlist-1", "confirm": true, "dry_run": false})
	if text := resultText(t, result); !result.IsError || !strings.Contains(text, "--disable-destructive") {
		t.Errorf("got %s", text)
	}
	if m := p.methods(); len(m) != 0 {
		t.Errorf("write requests were sent: %v", m)
	}
}

func TestDisableDestructive_AllowsMetadataDryRunPreviews(t *testing.T) {
	gets := 0
	writes := 0
	mc := &mockClient{
		disableDestructive: true,
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			gets++
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": "user-1", "Policy": map[string]any{"IsAdministrator": true}}}, dest)
			case "/Items":
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "item-1", "Name": "Copper Tide"}}}, dest)
			default:
				return jsonInto(map[string]any{"Id": "item-1", "Name": "Copper Tide"}, dest)
			}
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error {
			writes++
			return nil
		},
	}

	// Non-dry-run metadata writes fail before reading or writing server state.
	for _, call := range []map[string]any{
		{"action": "apply", "item_id": "item-1", "provider_name": "Tmdb", "provider_id": "provider-1"},
		{"action": "update", "item_id": "item-1", "overview": "Updated overview."},
		{"action": "batch_update", "item_ids": []string{"item-1"}, "tags": []string{"Festival Pick"}, "dry_run": false},
	} {
		gets = 0
		res := callTool(t, mc, "", "jellyfin_metadata", call)
		if text := resultText(t, res); !res.IsError || !strings.Contains(text, "--disable-destructive") {
			t.Errorf("%s: got %s", call["action"], text)
		}
		if gets != 0 || writes != 0 {
			t.Errorf("%s: got %d gets and %d writes, want 0", call["action"], gets, writes)
		}
	}

	// Dry-run previews stay available under --disable-destructive.
	for _, call := range []map[string]any{
		{"action": "update", "item_id": "item-1", "overview": "Updated overview.", "dry_run": true},
		{"action": "batch_update", "item_ids": []string{"item-1"}, "tags": []string{"Festival Pick"}},
		{"action": "batch_update", "item_ids": []string{"item-1"}, "tags": []string{"Festival Pick"}, "dry_run": true},
	} {
		res := callTool(t, mc, "", "jellyfin_metadata", call)
		if text := resultText(t, res); res.IsError || !strings.Contains(text, "Dry run, no changes made.") {
			t.Errorf("%s dry_run: got %s", call["action"], text)
		}
	}
	if writes != 0 {
		t.Errorf("dry-run previews sent %d writes", writes)
	}
}

func TestDisableDestructive_ImagesSingleSlotOverwriteRefusedWhileAdditiveAllowed(t *testing.T) {
	existing := []map[string]any{
		{"ImageType": "Primary", "ImageIndex": 0, "Width": 1000, "Height": 1500},
		{"ImageType": "Backdrop", "ImageIndex": 0, "Width": 1920, "Height": 1080},
	}
	writes := 0
	mc := &mockClient{
		disableDestructive: true,
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Items/item-1/Images" {
				return jsonInto(existing, dest)
			}
			return nil
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error {
			writes++
			return nil
		},
		postRawFunc: func(context.Context, string, url.Values, io.Reader, int64, string) error {
			writes++
			return nil
		},
	}

	validPNG := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

	// Occupied single-slot Primary writes are refused under --disable-destructive.
	for _, call := range []map[string]any{
		{"action": "upload", "item_id": "item-1", "image_type": "Primary", "image_data": validPNG},
		{"action": "remote_download", "item_id": "item-1", "image_type": "Primary", "image_url": "https://images.example.com/poster.jpg"},
	} {
		res := callTool(t, mc, "", "jellyfin_images", call)
		text := resultText(t, res)
		if !res.IsError || !strings.Contains(text, "--disable-destructive") {
			t.Errorf("%s occupied Primary: got %s", call["action"], text)
		}
		if want := "jellyfin_images action '" + call["action"].(string) + "'"; !strings.Contains(text, "jellyfin-mcp refused "+want) {
			t.Errorf("%s refusal doesn't name %s: %s", call["action"], want, text)
		}
	}
	if writes != 0 {
		t.Fatalf("occupied single-slot writes sent %d requests, want 0", writes)
	}

	// Empty single-slot (Logo) and multi-slot (Backdrop) writes remain allowed under --disable-destructive.
	logoRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
		"action": "upload", "item_id": "item-1", "image_type": "Logo", "image_data": validPNG,
	})
	if text := resultText(t, logoRes); logoRes.IsError || !strings.Contains(text, "added to empty Logo slot") {
		t.Errorf("empty Logo upload: %s", text)
	}
	backdropRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
		"action": "remote_download", "item_id": "item-1", "image_type": "Backdrop", "image_url": "https://images.example.com/backdrop.jpg",
	})
	if text := resultText(t, backdropRes); backdropRes.IsError || !strings.Contains(text, "appended as Backdrop") {
		t.Errorf("Backdrop remote_download: %s", text)
	}
	if writes != 2 {
		t.Errorf("additive writes = %d, want 2", writes)
	}

	// With --disable-destructive off, overwriting Primary discloses in-place replacement with no history.
	mc.disableDestructive = false
	replaceRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
		"action": "upload", "item_id": "item-1", "image_type": "Primary", "image_data": validPNG,
	})
	if text := resultText(t, replaceRes); replaceRes.IsError || !strings.Contains(text, "replacing the previous Primary image in place") || !strings.Contains(text, "no previous artwork history") {
		t.Errorf("Primary overwrite disclosure: %s", text)
	}
}

func TestDisableDestructive_LyricsOverwriteRefusedWhileAdditiveSubtitlesAndLyricsAllowed(t *testing.T) {
	writes := 0
	subUploads := 0
	mc := &mockClient{
		disableDestructive: true,
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Items/track-with-lyrics":
				return jsonInto(map[string]any{
					"Id":        "track-with-lyrics",
					"Name":      "Track One",
					"Type":      "Audio",
					"Path":      "/media/music/Artist A/Album A/01 - Track One.mp3",
					"HasLyrics": true,
					"MediaStreams": []any{
						map[string]any{"Index": 0, "Type": "Audio", "Codec": "mp3"},
						map[string]any{"Index": 1, "Type": "Lyric", "Path": "/media/music/Artist A/Album A/01 - Track One.lrc"},
					},
				}, dest)
			case "/Items/track-without-lyrics":
				return jsonInto(map[string]any{
					"Id":        "track-without-lyrics",
					"Name":      "Track Two",
					"Type":      "Audio",
					"Path":      "/media/music/Artist A/Album A/02 - Track Two.mp3",
					"HasLyrics": false,
					"MediaStreams": []any{
						map[string]any{"Index": 0, "Type": "Audio", "Codec": "mp3"},
					},
				}, dest)
			case "/Items/movie-with-sub":
				streams := []any{
					map[string]any{
						"Index":      1,
						"Type":       "Subtitle",
						"IsExternal": true,
						"Language":   "eng",
						"Codec":      "subrip",
						"Path":       "/media/movies/Sample Movie (1998)/Sample Movie (1998).eng.srt",
					},
				}
				if subUploads > 0 {
					streams = append([]any{
						map[string]any{
							"Index":      0,
							"Type":       "Subtitle",
							"IsExternal": true,
							"Language":   "eng",
							"Codec":      "subrip",
							"Path":       "/media/movies/Sample Movie (1998)/Sample Movie (1998).eng.0.srt",
						},
					}, streams...)
				}
				return jsonInto(map[string]any{
					"Id":           "movie-with-sub",
					"Name":         "Sample Movie",
					"Type":         "Movie",
					"MediaStreams": streams,
				}, dest)
			}
			return nil
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error {
			writes++
			return nil
		},
		postRawFunc: func(_ context.Context, endpoint string, _ url.Values, _ io.Reader, _ int64, _ string) error {
			writes++
			if strings.HasSuffix(endpoint, "/Subtitles") {
				subUploads++
			}
			return nil
		},
	}

	// Overwriting saved lyrics on an audio track is refused under --disable-destructive.
	for _, call := range []map[string]any{
		{"action": "download_lyrics", "item_id": "track-with-lyrics", "lyric_id": "lrclib_1"},
		{"action": "upload_lyrics", "item_id": "track-with-lyrics", "file_name": "Track One.lrc", "lyric_data": "[00:01.00] Line"},
	} {
		refused := callTool(t, mc, "", "jellyfin_subtitles_lyrics", call)
		refusedText := resultText(t, refused)
		if !refused.IsError || !strings.Contains(refusedText, "--disable-destructive") {
			t.Fatalf("%s on occupied lyric slot: %s", call["action"], refusedText)
		}
		if want := "jellyfin_subtitles_lyrics action '" + call["action"].(string) + "'"; !strings.Contains(refusedText, "jellyfin-mcp refused "+want) {
			t.Errorf("refusal text = %s", refusedText)
		}
	}
	if writes != 0 {
		t.Fatalf("occupied lyric slot sent %d writes, want 0", writes)
	}

	// Adding lyrics to a track without saved lyrics remains allowed under --disable-destructive.
	addedLyric := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "download_lyrics", "item_id": "track-without-lyrics", "lyric_id": "lrclib_2",
	})
	if text := resultText(t, addedLyric); addedLyric.IsError || !strings.Contains(text, "saved as new external lyrics for 'Track Two'") {
		t.Errorf("additive download_lyrics: %s", text)
	}
	uploadedLyric := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "upload_lyrics", "item_id": "track-without-lyrics", "file_name": "Track Two.lrc", "lyric_data": "[00:01.00] Line",
	})
	if text := resultText(t, uploadedLyric); uploadedLyric.IsError || !strings.Contains(text, "saved as new external lyrics for 'Track Two'") {
		t.Errorf("additive upload_lyrics: %s", text)
	}

	// Uploading a matching-language subtitle remains allowed under --disable-destructive
	// because Jellyfin writes a numbered sidecar file without overwriting existing tracks.
	subRes := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action":            "upload_subtitle",
		"item_id":           "movie-with-sub",
		"subtitle_format":   "srt",
		"subtitle_language": "eng",
		"subtitle_data":     "MQ0KMDA6MDA6MDEsMDAwIC0tPiAwMDowMDowMywwMDANCkxpbmUgQg0K",
	})
	subText := resultText(t, subRes)
	for _, want := range []string{"Sample Movie (1998).eng.0.srt", "subtitle stream index 0", "existing subtitle files were not overwritten", "2 external subtitle tracks"} {
		if subRes.IsError || !strings.Contains(subText, want) {
			t.Errorf("upload_subtitle missing %q: %s", want, subText)
		}
	}
	if writes != 3 {
		t.Errorf("additive writes = %d, want 3", writes)
	}

	// With --disable-destructive off, download_lyrics discloses in-place lyric replacement with no history.
	mc.disableDestructive = false
	replaced := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "download_lyrics", "item_id": "track-with-lyrics", "lyric_id": "lrclib_1",
	})
	replacedText := resultText(t, replaced)
	for _, want := range []string{"replacing existing saved lyric file '01 - Track One.lrc' in place", "no previous lyric version history"} {
		if replaced.IsError || !strings.Contains(replacedText, want) {
			t.Errorf("download_lyrics overwrite disclosure missing %q: %s", want, replacedText)
		}
	}
}

// A call that carries the user's acceptance of the confirmation form
// reports it, so the model need not guess whether the form was shown.
// Both typed JSON tools (jellyfin_playlists) and untyped plain-text tools
// (jellyfin_server) preserve valid output when prefixed.
func TestConfirmationNote_PrefixesConfirmedResults(t *testing.T) {
	deleted := 0
	restarted := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": "user-1", "Policy": map[string]any{"IsAdministrator": true}}}, dest)
			case "/Sessions":
				return jsonInto([]map[string]any{}, dest)
			case "/ScheduledTasks":
				return jsonInto([]map[string]any{}, dest)
			}
			return jsonInto(map[string]any{"Id": "playlist-1", "Name": "Road Trip"}, dest)
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error { deleted++; return nil },
		postNoContentFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
			if endpoint == "/System/Restart" {
				restarted++
			}
			return nil
		},
	}
	cs := newTestSession(t, mc, "")

	// 1. Typed tool (jellyfin_playlists): TextContent and StructuredContent stay identical JSON.
	args := map[string]any{"action": "delete", "playlist_id": "playlist-1"}
	warned, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_playlists", Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	warnedOut := structured[jf.PlaylistsOutput](t, warned)
	if !strings.Contains(warnedOut.Message, "Delete playlist 'Road Trip'?") || warnedOut.Status != "confirmation_required" || deleted != 0 {
		t.Fatalf("unconfirmed: %+v (deleted %d)", warnedOut, deleted)
	}
	confirmed, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "jellyfin_playlists", Arguments: args,
		InputResponses: mcp.InputResponseMap{"confirm": &mcp.ElicitResult{Action: "accept"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	confirmedOut := structured[jf.PlaylistsOutput](t, confirmed)
	if confirmedOut.Message != "Confirmed by the user. Playlist 'Road Trip' deleted." || deleted != 1 {
		t.Errorf("confirmed typed message = %q (deleted %d)", confirmedOut.Message, deleted)
	}
	var fromText, fromStructured any
	if err := json.Unmarshal([]byte(resultText(t, confirmed)), &fromText); err != nil {
		t.Fatalf("confirmed TextContent is not valid JSON: %v", err)
	}
	if err := jsonInto(confirmed.StructuredContent, &fromStructured); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromText, fromStructured) {
		t.Errorf("confirmed TextContent and StructuredContent differ:\ntext=%s\nstructured=%v", resultText(t, confirmed), confirmed.StructuredContent)
	}

	declined, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "jellyfin_playlists", Arguments: args,
		InputResponses: mcp.InputResponseMap{"confirm": &mcp.ElicitResult{Action: "decline"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	declinedOut := structured[jf.PlaylistsOutput](t, declined)
	if declinedOut.Message != "The user didn't confirm, so nothing changed." || declinedOut.Status != "declined" || deleted != 1 {
		t.Errorf("declined: %+v (deleted %d)", declinedOut, deleted)
	}

	// 2. Untyped plain-text tool (jellyfin_server): plain text is prefixed directly.
	confirmedPlain, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "jellyfin_server", Arguments: map[string]any{"action": "restart"},
		InputResponses: mcp.InputResponseMap{"confirm": &mcp.ElicitResult{Action: "accept"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if txt := resultText(t, confirmedPlain); !strings.HasPrefix(txt, "Confirmed by the user. ") || restarted != 1 {
		t.Errorf("confirmed untyped text = %q (restarted %d)", txt, restarted)
	}
}

// On a protocol before 2026-07-28 the SDK answers the form inside the call,
// so the confirmation is recorded on the call's context, and the note still
// reaches the client on both typed JSON and untyped plain-text tools.
func TestConfirmationNote_LegacyProtocol(t *testing.T) {
	deleted := 0
	restarted := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": "user-1", "Policy": map[string]any{"IsAdministrator": true}}}, dest)
			case "/Sessions", "/ScheduledTasks":
				return jsonInto([]map[string]any{}, dest)
			}
			return jsonInto(map[string]any{"Id": "playlist-1", "Name": "Road Trip"}, dest)
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error { deleted++; return nil },
		postNoContentFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
			if endpoint == "/System/Restart" {
				restarted++
			}
			return nil
		},
	}
	forms := 0
	cs := newClientSession(t, mc, "", &mcp.ClientOptions{
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			forms++
			return &mcp.ElicitResult{Action: "accept"}, nil
		},
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})

	result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_playlists", Arguments: map[string]any{"action": "delete", "playlist_id": "playlist-1"}})
	if err != nil {
		t.Fatal(err)
	}
	out := structured[jf.PlaylistsOutput](t, result)
	if out.Message != "Confirmed by the user. Playlist 'Road Trip' deleted." || deleted != 1 || forms != 1 {
		t.Errorf("got %q (deleted %d, forms %d)", out.Message, deleted, forms)
	}

	plainRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_server", Arguments: map[string]any{"action": "restart"}})
	if err != nil {
		t.Fatal(err)
	}
	if txt := resultText(t, plainRes); !strings.HasPrefix(txt, "Confirmed by the user. ") || restarted != 1 || forms != 2 {
		t.Errorf("got untyped %q (restarted %d, forms %d)", txt, restarted, forms)
	}
}
