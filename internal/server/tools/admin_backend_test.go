package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// The recency window compares instants, so a device just inside it is listed
// whatever the server's time zone, and its last activity is shown in that
// zone.
func TestDevices_ListRecencyWindow(t *testing.T) {
	inZone(t, time.FixedZone("UTC+9", 9*60*60))
	now := time.Now().UTC()
	inside := now.Add(-23 * time.Hour)
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{"Items": []map[string]any{
				{"Id": "dev-inside", "Name": "Test Device 1", "DateLastActivity": inside.Format("2006-01-02T15:04:05.0000000Z")},
				{"Id": "dev-outside", "Name": "Test Device 2", "DateLastActivity": now.Add(-25 * time.Hour).Format("2006-01-02T15:04:05.0000000Z")},
				{"Id": "dev-unknown", "Name": "Test Device 3", "DateLastActivity": ""},
			}}, dest)
		},
	}
	text := resultText(t, callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "list", "days": 1}))
	if !strings.Contains(text, "dev-inside") || strings.Contains(text, "dev-outside") || strings.Contains(text, "dev-unknown") {
		t.Errorf("want only the device active within the last day: %s", text)
	}
	if want := inside.In(time.Local).Format(time.RFC3339); !strings.Contains(text, want) {
		t.Errorf("want last_activity %s in the server's zone: %s", want, text)
	}
}

// backup_manifest shows what a backup holds, in the server's time zone, and
// explains a file that is missing or not a Jellyfin backup.
func TestServer_BackupManifest(t *testing.T) {
	inZone(t, time.FixedZone("UTC-7", -7*60*60))
	var sent url.Values
	answer := func(dest any) error {
		return jsonInto(map[string]any{
			"ServerVersion": "12.1.0", "BackupEngineVersion": "0.2.0",
			"DateCreated": "2026-03-05T03:30:00.0000000Z", "Path": "/config/data/backups/jellyfin-backup-1.zip",
			"Options": map[string]any{"Metadata": true, "Trickplay": false, "Subtitles": false, "Database": true},
		}, dest)
	}
	mc := &mockClient{getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
		if endpoint != "/Backup/Manifest" {
			t.Errorf("unexpected endpoint %s", endpoint)
		}
		sent = params
		return answer(dest)
	}}
	result := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "backup_manifest", "file_name": "jellyfin-backup-1.zip"})
	text := resultText(t, result)
	if result.IsError || sent.Get("path") != "jellyfin-backup-1.zip" {
		t.Fatalf("sent %v: %s", sent, text)
	}
	for _, want := range []string{`"server_version":"12.1.0"`, `"date_created":"2026-03-04T20:30:00-07:00"`, `"database"`, `"metadata"`} {
		if !strings.Contains(text, want) {
			t.Errorf("want %s in: %s", want, text)
		}
	}
	if strings.Contains(text, `"trickplay"`) || strings.Contains(text, `"subtitles"`) {
		t.Errorf("lists contents the backup does not hold: %s", text)
	}

	for _, tt := range []struct {
		name   string
		answer func(dest any) error
		want   string
	}{
		{"not a backup", func(any) error { return nil }, `"jellyfin-backup-1.zip" is not a Jellyfin backup archive.`},
		{"missing", func(any) error { return &jf.APIError{StatusCode: 404} }, `Jellyfin's backup folder has no file named "jellyfin-backup-1.zip".`},
		{"unreadable", func(any) error { return errors.New("API error 500: failed") }, `Failed to read the backup "jellyfin-backup-1.zip": API error 500: failed`},
	} {
		answer = tt.answer
		result := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "backup_manifest", "file_name": "jellyfin-backup-1.zip"})
		text := resultText(t, result)
		if !result.IsError || !strings.Contains(text, tt.want) {
			t.Errorf("%s: %s", tt.name, text)
		}
		if tt.name != "not a backup" && !strings.Contains(text, "Use 'list_backups' to find backups.") {
			t.Errorf("%s: no pointer to list_backups: %s", tt.name, text)
		}
	}
	result = callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "backup_manifest"})
	if !result.IsError || !strings.Contains(resultText(t, result), "file_name is required") {
		t.Errorf("no file name: %s", resultText(t, result))
	}
}

// create_backup names the backup's contents with the DTO's own keys, renders
// the synchronous BackupManifestDto on 200, and warns against retrying on
// OutcomeUnknown timeouts/gateway errors.
func TestServer_CreateBackupBody(t *testing.T) {
	inZone(t, time.FixedZone("UTC-7", -7*60*60))
	var body any
	mc := &mockClient{postFunc: func(_ context.Context, endpoint string, _ url.Values, reqBody any, dest any) error {
		if endpoint != "/Backup/Create" {
			t.Errorf("unexpected endpoint %s", endpoint)
		}
		body = reqBody
		return jsonInto(map[string]any{
			"ServerVersion":       "12.4.0",
			"BackupEngineVersion": "0.2.0",
			"DateCreated":         "2026-11-21T20:30:00.0000000Z",
			"Path":                "/config/data/backups/jellyfin-backup-20261121203000.zip",
			"Options":             map[string]any{"Metadata": true, "Trickplay": true, "Subtitles": true, "Database": true},
		}, dest)
	}}
	res := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "create_backup"})
	text := resultText(t, res)
	if res.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	want := map[string]any{"Metadata": true, "Trickplay": true, "Subtitles": true, "Database": true}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body %v, want %v", body, want)
	}
	for _, substr := range []string{
		"Backup completed",
		`"file_name":"jellyfin-backup-20261121203000.zip"`,
		`"path":"/config/data/backups/jellyfin-backup-20261121203000.zip"`,
		`"contents":["database","metadata","subtitles","trickplay"]`,
		"media files are not included",
	} {
		if !strings.Contains(text, substr) {
			t.Errorf("create_backup result missing %q: %s", substr, text)
		}
	}

	timeoutMC := &mockClient{postFunc: func(_ context.Context, _ string, _ url.Values, _ any, _ any) error {
		return &jf.APIError{StatusCode: 504, Body: "Gateway Timeout"}
	}}
	timeoutRes := callTool(t, timeoutMC, "", "jellyfin_server", map[string]any{"action": "create_backup"})
	timeoutText := resultText(t, timeoutRes)
	if !timeoutRes.IsError || !strings.Contains(timeoutText, "Do not call create_backup again") || !strings.Contains(timeoutText, "list_backups") {
		t.Errorf("expected OutcomeUnknown no-retry guidance, got (isError=%v): %s", timeoutRes.IsError, timeoutText)
	}

	listMC := &mockClient{getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		if endpoint != "/Backup" {
			t.Errorf("unexpected endpoint %s", endpoint)
		}
		return jsonInto([]map[string]any{
			{
				"ServerVersion": "12.1.0",
				"DateCreated":   "2026-03-05T03:30:00.0000000Z",
				"Path":          "/config/data/backups/jellyfin-backup-older.zip",
				"Options":       map[string]any{"Database": true},
			},
			{
				"ServerVersion": "12.4.0",
				"DateCreated":   "2026-11-14T20:01:02.0000000Z",
				"Path":          "/config/data/backups/jellyfin-backup-newer.zip",
				"Options":       map[string]any{"Database": true, "Metadata": true},
			},
		}, dest)
	}}
	listText := resultText(t, callTool(t, listMC, "", "jellyfin_server", map[string]any{"action": "list_backups"}))
	if i, j := strings.Index(listText, "jellyfin-backup-newer.zip"), strings.Index(listText, "jellyfin-backup-older.zip"); i < 0 || j < 0 || i > j {
		t.Errorf("expected newest backup first with file_name, got: %s", listText)
	}
	if !strings.Contains(listText, "call backup_manifest with file_name") {
		t.Errorf("expected backup_manifest pointer in list_backups header, got: %s", listText)
	}
}

// Devices are listed newest first by the instant of their last activity, also
// across a daylight saving change: in Los Angeles on 2026-11-01, 01:10 PST is
// later than 01:30 PDT.
func TestDevices_ListNewestFirstAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	inZone(t, loc)
	mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Items": []map[string]any{
			{"Id": "dev-pdt", "Name": "Test Device 1", "DateLastActivity": "2026-11-01T08:30:00.0000000Z"},
			{"Id": "dev-pst", "Name": "Test Device 2", "DateLastActivity": "2026-11-01T09:10:00.0000000Z"},
		}}, dest)
	}}
	text := resultText(t, callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "list", "days": 0}))
	if i, j := strings.Index(text, "dev-pst"), strings.Index(text, "dev-pdt"); i < 0 || j < 0 || i > j {
		t.Errorf("want dev-pst (01:10 PST) before dev-pdt (01:30 PDT): %s", text)
	}
}

// The livetv configuration section carries tuner URLs and listing-provider
// accounts, which are redacted as the tuners action redacts them.
func TestServer_GetConfigSection_RedactsLiveTVCredentials(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if !strings.EqualFold(endpoint, "/System/Configuration/livetv") {
				t.Errorf("endpoint = %q", endpoint)
			}
			return jsonInto(map[string]any{
				"TunerHosts":       []map[string]any{{"Id": "tuner-1", "Url": "http://account:secret-a@iptv.example.com/get.php?password=secret-b"}},
				"ListingProviders": []map[string]any{{"Id": "provider-1", "Username": "account", "Password": "secret-c", "ListingsId": "lineup-1"}},
				"RecordingPath":    "/data/recordings",
			}, dest)
		},
	}
	result := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "get_config_section", "key": "LiveTV"})
	text := resultText(t, result)
	if result.IsError {
		t.Fatal(text)
	}
	for _, secret := range []string{"secret-a", "secret-b", "secret-c", "account"} {
		if strings.Contains(text, secret) {
			t.Errorf("result leaks %q: %s", secret, text)
		}
	}
	for _, want := range []string{`"http://iptv.example.com (path, credentials, and query removed)"`, `"Username":"(redacted)"`, `"Password":"(redacted)"`, `"lineup-1"`, `"/data/recordings"`} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in result, got: %s", want, text)
		}
	}
}

// revoke_api_key names the key by its application, because api_keys shows
// tokens masked, and sends the full token to the delete route.
func TestDevices_RevokeAPIKeyByAppName(t *testing.T) {
	keys := []map[string]any{
		{"AccessToken": "tokentokentokentokentokentokenaaaa", "AppName": "App A"},
		{"AccessToken": "tokentokentokentokentokentokenbbbb", "AppName": "App B"},
		{"AccessToken": "tokentokentokentokentokentokencccc", "AppName": "App B"},
	}
	var deleted []string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint != "/Auth/Keys" {
				t.Errorf("GET %s", endpoint)
			}
			return jsonInto(map[string]any{"Items": keys}, dest)
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			deleted = append(deleted, endpoint)
			return nil
		},
	}
	result := callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "revoke_api_key", "app_name": "App A", "confirm": true})
	if text := resultText(t, result); result.IsError || !strings.Contains(text, "'App A' revoked") {
		t.Errorf("got %s", text)
	}
	if !slices.Equal(deleted, []string{"/Auth/Keys/tokentokentokentokentokentokenaaaa"}) {
		t.Errorf("deleted %v", deleted)
	}
	for name, want := range map[string]string{"App B": "2 API keys are named", "App Z": "No API key is named"} {
		result := callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "revoke_api_key", "app_name": name, "confirm": true})
		if text := resultText(t, result); !result.IsError || !strings.Contains(text, want) {
			t.Errorf("%s: got %s", name, text)
		}
	}
	if len(deleted) != 1 {
		t.Errorf("ambiguous or unknown names caused deletes: %v", deleted)
	}
	result = callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "revoke_api_key", "key": "tokentokentokentokentokentokencccc", "confirm": true})
	if text := resultText(t, result); result.IsError || strings.Contains(text, "tokentokentokentokentokentokencccc") {
		t.Errorf("full key: got %s", text)
	}
	if deleted[len(deleted)-1] != "/Auth/Keys/tokentokentokentokentokentokencccc" {
		t.Errorf("deleted %v", deleted)
	}
	if text := resultText(t, result); !strings.Contains(text, "'App B' revoked") {
		t.Errorf("expected matched key app name in result, got %s", text)
	}

	// Unknown full token fails before confirmation or DELETE, never reporting success.
	unknownTok := callTool(t, mc, "", "jellyfin_devices", map[string]any{
		"action":  "revoke_api_key",
		"key":     "000000000000000000000000deadbeef",
		"confirm": true,
	})
	if text := resultText(t, unknownTok); !unknownTok.IsError || !strings.Contains(text, "No API key matches token") || strings.Contains(text, "deadbeef0000") {
		t.Errorf("unknown token: got %s", text)
	}

	// Passing both key and a mismatched app_name fails before confirmation or DELETE.
	mismatch := callTool(t, mc, "", "jellyfin_devices", map[string]any{
		"action":   "revoke_api_key",
		"key":      "tokentokentokentokentokentokenaaaa",
		"app_name": "App B",
		"confirm":  true,
	})
	if text := resultText(t, mismatch); !mismatch.IsError || !strings.Contains(text, "belongs to API key 'App A', not 'App B'") {
		t.Errorf("mismatched app_name: got %s", text)
	}
	if len(deleted) != 2 {
		t.Errorf("unknown or mismatched revoke caused extra deletes: %v", deleted)
	}
}

// devices.get returns curated snake_case fields on both full and read-only
// toolsets, never leaking a device's session AccessToken or DeviceProfile.
func TestDevices_GetProjectsFieldsAndDropsSecrets(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint != "/Devices/Info" {
				t.Fatalf("unexpected endpoint %s", endpoint)
			}
			switch params.Get("id") {
			case "living-room-tv-1":
				return jsonInto(map[string]any{
					"Id":               "living-room-tv-1",
					"Name":             "Stream Box",
					"CustomName":       "Living Room TV",
					"AccessToken":      "session-secret-token-0123456789abcdef",
					"AppName":          "Jellyfin Android TV",
					"AppVersion":       "0.18.4",
					"LastUserName":     "viewer",
					"LastUserId":       "c6e16c23649e4efe9367df9871d55d42",
					"DateLastActivity": "2026-11-20T22:00:00Z",
					"Capabilities": map[string]any{
						"SupportsMediaControl": true,
						"DeviceProfile":        map[string]any{"Name": "AndroidTV-libVLC"},
					},
				}, dest)
			case "plain-device-1":
				return jsonInto(map[string]any{
					"Id":               "plain-device-1",
					"Name":             "Desk Browser",
					"AccessToken":      "session-secret-token-fedcba9876543210",
					"AppName":          "Jellyfin Web",
					"AppVersion":       "10.11.0",
					"LastUserName":     "viewer",
					"DateLastActivity": "2026-11-20T22:05:00Z",
				}, dest)
			default:
				return &jf.APIError{StatusCode: 404, Body: "Device not found"}
			}
		},
	}

	for _, toolsets := range []string{"", "monitor-server"} {
		result := callTool(t, mc, toolsets, "jellyfin_devices", map[string]any{
			"action":    "get",
			"device_id": "  living-room-tv-1  ",
		})
		text := resultText(t, result)
		if result.IsError {
			t.Fatalf("toolsets=%q unexpected error: %s", toolsets, text)
		}
		for _, forbidden := range []string{
			"session-secret-token-0123456789abcdef",
			"AccessToken",
			"access_token",
			"Capabilities",
			"DeviceProfile",
			"AndroidTV-libVLC",
			"LastUserId",
		} {
			if strings.Contains(text, forbidden) {
				t.Errorf("toolsets=%q leaked %q in %s", toolsets, forbidden, text)
			}
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatalf("toolsets=%q decode: %v\n%s", toolsets, err, text)
		}
		if got["id"] != "living-room-tv-1" || got["name"] != "Living Room TV" || got["custom_name"] != nil || got["reported_name"] != "Stream Box" || got["app_name"] != "Jellyfin Android TV" || got["app_version"] != "0.18.4" || got["last_user"] != "viewer" {
			t.Errorf("toolsets=%q unexpected projection: %v", toolsets, got)
		}

		plain := callTool(t, mc, toolsets, "jellyfin_devices", map[string]any{
			"action":    "get",
			"device_id": "plain-device-1",
		})
		plainText := resultText(t, plain)
		if plain.IsError || strings.Contains(plainText, "session-secret-token") || strings.Contains(plainText, "custom_name") || strings.Contains(plainText, "reported_name") {
			t.Errorf("toolsets=%q plain device unexpected output: %s", toolsets, plainText)
		}

		miss := callTool(t, mc, toolsets, "jellyfin_devices", map[string]any{
			"action":    "get",
			"device_id": "missing-device-99",
		})
		missText := resultText(t, miss)
		if !miss.IsError || !strings.Contains(missText, "No device has ID 'missing-device-99'") || !strings.Contains(missText, "action='list'") {
			t.Errorf("toolsets=%q expected clean 404 hint, got: %s", toolsets, missText)
		}
	}
}

// Every config read redacts secret-named keys, whatever the section, and a
// write that carries the redaction marker is refused before anything is sent.
func TestServer_ConfigReadsRedactSecretsAndWritesRefuseThem(t *testing.T) {
	posts := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{
				"CertificatePassword": "secret-a",
				"CertificatePath":     "/config/cert.pfx",
				"RequireHttps":        true,
				"EmptyPassword":       "",
				"Nested":              map[string]any{"ApiKey": "secret-b", "Port": 8096},
				"Hosts":               []any{map[string]any{"Token": "secret-c", "Name": "host-1"}},
			}, dest)
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error { posts++; return nil },
	}
	for _, args := range []map[string]any{
		{"action": "get_config_section", "key": "network"},
		{"action": "get_config"},
	} {
		for _, toolsets := range []string{"", "monitor-server"} {
			result := callTool(t, mc, toolsets, "jellyfin_server", args)
			text := resultText(t, result)
			if result.IsError {
				t.Fatalf("%v on %q: %s", args, toolsets, text)
			}
			for _, secret := range []string{"secret-a", "secret-b", "secret-c"} {
				if strings.Contains(text, secret) {
					t.Errorf("%v on %q leaks %q: %s", args, toolsets, secret, text)
				}
			}
			for _, want := range []string{`"CertificatePassword":"(redacted)"`, `"ApiKey":"(redacted)"`, `"Token":"(redacted)"`, `"EmptyPassword":""`, `"/config/cert.pfx"`, `"RequireHttps":true`, `"host-1"`, `8096`} {
				if !strings.Contains(text, want) {
					t.Errorf("%v on %q: expected %q in %s", args, toolsets, want, text)
				}
			}
		}
	}
	result := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "update_config_section", "key": "network", "config": map[string]any{"CertificatePassword": "(redacted)", "RequireHttps": false}, "confirm": true})
	if text := resultText(t, result); !result.IsError || !strings.Contains(text, "Nothing was changed") || !strings.Contains(text, "Send only the fields to change") {
		t.Errorf("redacted write: got %s", text)
	}
	if posts != 0 {
		t.Errorf("%d POSTs after a redacted write, want 0", posts)
	}
}

// A livetv section built from get_config_section output carries redaction
// markers, and writing it back would replace the real values.
func TestServer_UpdateConfigSection_RefusesRedactedLiveTV(t *testing.T) {
	posts := 0
	mc := &mockClient{postNoContentFunc: func(context.Context, string, url.Values, any) error { posts++; return nil }}
	redacted := map[string]any{"TunerHosts": []any{map[string]any{"Url": "http://iptv.example.com (path, credentials, and query removed)"}}}
	result := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "update_config_section", "key": "livetv", "config": redacted, "confirm": true})
	if text := resultText(t, result); !result.IsError || !strings.Contains(text, "redacted values") {
		t.Errorf("got %s", text)
	}
	clean := map[string]any{"TunerHosts": []any{map[string]any{"Url": "http://tuner.example.com:5004"}}}
	result = callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "update_config_section", "key": "livetv", "config": clean, "confirm": true})
	if text := resultText(t, result); result.IsError {
		t.Errorf("clean config refused: %s", text)
	}
	if posts != 1 {
		t.Errorf("%d POSTs, want 1", posts)
	}
}

func TestTasks_SetTriggersFormatsScheduleAndWarnsOnEmpty(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/ScheduledTasks/task-1" {
				return jsonInto(map[string]any{"Name": "Scan Media Library"}, dest)
			}
			return nil
		},
	}

	emptyRes := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action":   "set_task_triggers",
		"task_id":  "task-1",
		"triggers": []any{},
	})
	if text := resultText(t, emptyRes); !strings.Contains(text, "Remove all scheduled triggers from task 'Scan Media Library'?") || !strings.Contains(text, "only run when started manually") {
		t.Errorf("empty triggers warning = %s", text)
	}

	schedRes := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action":  "set_task_triggers",
		"task_id": "task-1",
		"triggers": []any{
			map[string]any{"Type": "DailyTrigger", "TimeOfDayTicks": float64(2 * 3600 * 10_000_000)},
			map[string]any{"Type": "IntervalTrigger", "IntervalTicks": float64(12 * 3600 * 10_000_000)},
		},
	})
	schedText := resultText(t, schedRes)
	for _, want := range []string{"Replace scheduled triggers for task 'Scan Media Library' with: daily at 02:00, every 12 hours?"} {
		if !strings.Contains(schedText, want) {
			t.Errorf("missing %q in %s", want, schedText)
		}
	}
}

func TestPlugins_GatesDisableInstallConfigMergeAndRepoDiff(t *testing.T) {
	var posts []postCall
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Plugins":
				return jsonInto([]map[string]any{{
					"Id": "plug-1", "Name": "Sample Plugin", "Version": "1.2.0", "CanUninstall": true,
				}}, dest)
			case "/Plugins/plug-1/Configuration":
				return jsonInto(map[string]any{"AutoSkip": false, "MaxSeconds": float64(90)}, dest)
			case "/Repositories":
				return jsonInto([]map[string]any{
					{"Name": "Jellyfin Stable", "Url": "https://repo.jellyfin.org/files/plugin/manifest.json", "Enabled": true},
				}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: params, body: body})
			return nil
		},
	}

	disableRes := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
		"action": "disable", "plugin_id": "plug-1", "version": "1.2.0",
	})
	if text := resultText(t, disableRes); !strings.Contains(text, "CONFIRMATION REQUIRED") || !strings.Contains(text, "Disable plugin 'Sample Plugin' (version 1.2.0)?") {
		t.Errorf("disable gate = %s", text)
	}

	installRes := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
		"action": "install", "package_name": "Sample Plugin", "version": "1.2.0", "repository_url": "https://custom.example.com/manifest.json",
	})
	if text := resultText(t, installRes); !strings.Contains(text, "CONFIRMATION REQUIRED") || !strings.Contains(text, "Install plugin package 'Sample Plugin' (version 1.2.0) from https://custom.example.com/manifest.json?") || !strings.Contains(text, "third-party code") {
		t.Errorf("install gate = %s", text)
	}

	cfgPrompt := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
		"action": "update_config", "plugin_id": "plug-1", "config": map[string]any{"AutoSkip": true},
	})
	if text := resultText(t, cfgPrompt); !strings.Contains(text, "Update configuration for plugin 'Sample Plugin'?") || !strings.Contains(text, "AutoSkip: false -> true") || !strings.Contains(text, "Other plugin settings stay unchanged.") {
		t.Errorf("update_config prompt = %s", text)
	}
	if len(posts) != 0 {
		t.Fatalf("posts before confirmation = %d, want 0", len(posts))
	}

	cfgApply := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
		"action": "update_config", "plugin_id": "plug-1", "config": map[string]any{"AutoSkip": true}, "confirm": true,
	})
	if cfgApply.IsError || len(posts) != 1 {
		t.Fatalf("update_config apply failed: %s", resultText(t, cfgApply))
	}
	wantCfg := bodyShape(t, map[string]any{"AutoSkip": true, "MaxSeconds": float64(90)})
	if got := bodyShape(t, posts[0].body); !reflect.DeepEqual(got, wantCfg) {
		t.Errorf("merged plugin config = %v, want %v", got, wantCfg)
	}

	repoRes := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
		"action": "set_repos",
		"repos": []any{
			map[string]any{"Name": "Community Repo", "Url": "https://plugins.example.com/manifest.json"},
		},
	})
	repoText := resultText(t, repoRes)
	for _, want := range []string{
		"add 'Community Repo' (https://plugins.example.com/manifest.json)",
		"remove 'Jellyfin Stable' (https://repo.jellyfin.org/files/plugin/manifest.json)",
		"third-party code",
	} {
		if !strings.Contains(repoText, want) {
			t.Errorf("missing %q in %s", want, repoText)
		}
	}

	unchangedRepos := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
		"action": "set_repos",
		"repos": []any{
			map[string]any{"Name": "Jellyfin Stable", "Url": "https://repo.jellyfin.org/files/plugin/manifest.json"},
		},
	})
	if unchangedRepos.IsError || !strings.Contains(resultText(t, unchangedRepos), "already match the given list; nothing changed") || len(posts) != 1 {
		t.Errorf("unchanged set_repos = %s (posts=%d)", resultText(t, unchangedRepos), len(posts))
	}

	disabledRepo := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
		"action": "set_repos",
		"repos": []any{
			map[string]any{"Name": "Jellyfin Stable", "Url": "https://repo.jellyfin.org/files/plugin/manifest.json", "Enabled": false},
		},
	})
	if disabledRepo.IsError || !strings.Contains(resultText(t, disabledRepo), "CONFIRMATION REQUIRED") {
		t.Errorf("disabling repo should still gate, got: %s", resultText(t, disabledRepo))
	}
}

func TestServer_UpdateConfigSectionMergesAndRestoreBackupInspectsManifest(t *testing.T) {
	inZone(t, time.UTC)
	var posts []postCall
	manifestErr := error(nil)
	manifestDoc := map[string]any{
		"ServerVersion":       "10.11.0",
		"BackupEngineVersion": "0.2.0",
		"DateCreated":         "2026-04-10T12:00:00Z",
		"Options":             map[string]any{"Database": true, "Metadata": true, "Subtitles": false, "Trickplay": false},
	}
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/System/Configuration/encoding":
				return jsonInto(map[string]any{"EnableThrottling": false, "DownMixAudioBoost": float64(2)}, dest)
			case "/System/Configuration/branding":
				return jsonInto(map[string]any{"SplashscreenEnabled": false}, dest)
			case "/System/Info":
				return jsonInto(map[string]any{"HasPendingRestart": false}, dest)
			case "/Backup/Manifest":
				if manifestErr != nil {
					return manifestErr
				}
				if manifestDoc == nil {
					return nil
				}
				return jsonInto(manifestDoc, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: params, body: body})
			return nil
		},
	}

	secPrompt := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section", "key": "encoding", "config": map[string]any{"EnableThrottling": true},
	})
	if text := resultText(t, secPrompt); !strings.Contains(text, "Update server 'encoding' configuration section?") || !strings.Contains(text, "EnableThrottling: false -> true") {
		t.Errorf("section prompt = %s", text)
	}
	brandingRead := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "get_config_section", "key": "branding",
	})
	if text := resultText(t, brandingRead); brandingRead.IsError || !strings.Contains(text, "CustomCss, LoginDisclaimer") {
		t.Errorf("branding read omitted unset nullable fields note: %s", text)
	}

	secApply := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section", "key": "encoding", "config": map[string]any{"EnableThrottling": true}, "confirm": true,
	})
	if text := resultText(t, secApply); secApply.IsError || !strings.Contains(text, "EnableThrottling: false -> true") || !strings.Contains(text, "No server restart is needed.") {
		t.Errorf("section apply = %s", text)
	}
	if len(posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(posts))
	}
	wantSec := bodyShape(t, map[string]any{"EnableThrottling": true, "DownMixAudioBoost": float64(2)})
	if got := bodyShape(t, posts[0].body); !reflect.DeepEqual(got, wantSec) {
		t.Errorf("merged section = %v, want %v", got, wantSec)
	}

	restorePrompt := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "restore_backup", "file_name": "backup-1.zip",
	})
	restoreText := resultText(t, restorePrompt)
	for _, want := range []string{"Restore the server from backup 'backup-1.zip'", "created 2026-04-10T12:00:00Z", "Jellyfin 10.11.0", "replaces current database, metadata"} {
		if !strings.Contains(restoreText, want) {
			t.Errorf("missing %q in %s", want, restoreText)
		}
	}

	manifestDoc = nil
	notArchive := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "restore_backup", "file_name": "notes.txt",
	})
	if !notArchive.IsError || !strings.Contains(resultText(t, notArchive), "is not a Jellyfin backup archive") {
		t.Errorf("expected non-archive refusal before gating, got: %s", resultText(t, notArchive))
	}

	manifestErr = &jf.APIError{StatusCode: 404}
	missing := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "restore_backup", "file_name": "missing.zip",
	})
	if !missing.IsError || !strings.Contains(resultText(t, missing), "no file named") {
		t.Errorf("expected 404 refusal before gating, got: %s", resultText(t, missing))
	}
}

func TestDevices_CreateAPIKeyGateAndSelfRevocationWarning(t *testing.T) {
	const selfToken = "self-mcp-token-0000000000000000"
	t.Setenv("JELLYFIN_API_KEY", selfToken)
	writes := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Auth/Keys" {
				return jsonInto(map[string]any{"Items": []map[string]any{
					{"AccessToken": selfToken, "AppName": "jellyfin-mcp"},
				}}, dest)
			}
			return nil
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error { writes++; return nil },
		delFunc:           func(context.Context, string, url.Values) error { writes++; return nil },
	}

	createPrompt := callTool(t, mc, "", "jellyfin_devices", map[string]any{
		"action": "create_api_key", "app_name": "External Integration",
	})
	if text := resultText(t, createPrompt); !strings.Contains(text, "CONFIRMATION REQUIRED") || !strings.Contains(text, "full administrator access") {
		t.Errorf("create_api_key prompt = %s", text)
	}

	selfPrompt := callTool(t, mc, "", "jellyfin_devices", map[string]any{
		"action": "revoke_api_key", "app_name": "jellyfin-mcp",
	})
	if text := resultText(t, selfPrompt); !strings.Contains(text, "JELLYFIN_API_KEY currently used by this MCP server") || !strings.Contains(text, "locks out this MCP connection") {
		t.Errorf("self revoke warning = %s", text)
	}
	if writes != 0 {
		t.Errorf("writes without confirmation = %d, want 0", writes)
	}

	created := callTool(t, mc, "", "jellyfin_devices", map[string]any{
		"action": "create_api_key", "app_name": "External Integration", "confirm": true,
	})
	if created.IsError || writes != 1 {
		t.Fatalf("confirmed create_api_key = %s (writes=%d)", resultText(t, created), writes)
	}
	for _, want := range []string{"Dashboard -> Administration -> API Keys", "'api_keys' masks tokens"} {
		if !strings.Contains(resultText(t, created), want) {
			t.Errorf("missing %q in %s", want, resultText(t, created))
		}
	}
}

func TestServer_ConfigSection_TranscodingAliasesAndUpdate404Hint(t *testing.T) {
	var requested []string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			requested = append(requested, endpoint)
			if endpoint == "/System/Configuration/encoding" {
				return jsonInto(map[string]any{"HardwareAccelerationType": "nvenc"}, dest)
			}
			return &jf.APIError{StatusCode: 404}
		},
	}

	for _, alias := range []string{"MediaEncoding", "transcoding", " EncodingOptions "} {
		res := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "get_config_section",
			"key":    alias,
		})
		txt := resultText(t, res)
		if res.IsError {
			t.Fatalf("get_config_section(%q) unexpected error: %s", alias, txt)
		}
		if !strings.Contains(txt, "Config section 'encoding':") || !strings.Contains(txt, "nvenc") {
			t.Errorf("get_config_section(%q) = %s", alias, txt)
		}
	}
	for _, ep := range requested {
		if ep != "/System/Configuration/encoding" {
			t.Errorf("requested endpoint %q, want /System/Configuration/encoding", ep)
		}
	}

	updateAlias := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section",
		"key":    "MediaEncoding",
		"config": map[string]any{"HardwareAccelerationType": "qsv"},
	})
	if txt := resultText(t, updateAlias); updateAlias.IsError || !strings.Contains(txt, "Update server 'encoding' configuration section?") {
		t.Errorf("update_config_section(MediaEncoding) = %s", txt)
	}

	update404 := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section",
		"key":    "UnknownXmlSection",
		"config": map[string]any{"Foo": "bar"},
	})
	txt404 := resultText(t, update404)
	if !update404.IsError || !strings.Contains(txt404, "Valid named sections include encoding (transcoding)") {
		t.Errorf("expected 404 section hint on update_config_section, got: %s", txt404)
	}
}

func TestServerAndPlugins_RejectUnknownOrMistypedConfigFieldsBeforeGate(t *testing.T) {
	posts := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/System/Configuration/branding":
				return jsonInto(map[string]any{"SplashscreenEnabled": false}, dest)
			case "/System/Configuration/encoding":
				return jsonInto(map[string]any{"EnableThrottling": false, "H264Crf": float64(23)}, dest)
			case "/Plugins":
				return jsonInto([]map[string]any{{"Id": "plug-1", "Name": "Sample Plugin", "Version": "1.0.0", "CanUninstall": true}}, dest)
			case "/Plugins/plug-1/Configuration":
				return jsonInto(map[string]any{"AutoSkip": false, "MaxSeconds": float64(90)}, dest)
			}
			return nil
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error { posts++; return nil },
	}

	snakeBranding := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section", "key": "branding", "config": map[string]any{"login_disclaimer": "Test server only"}, "confirm": true,
	})
	if txt := resultText(t, snakeBranding); !snakeBranding.IsError || !strings.Contains(txt, "Did you mean 'LoginDisclaimer'?") {
		t.Errorf("snake_case branding = %s", txt)
	}

	wrongSection := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section", "key": "encoding", "config": map[string]any{"EnableRemoteAccess": true}, "confirm": true,
	})
	if txt := resultText(t, wrongSection); !wrongSection.IsError || !strings.Contains(txt, "belongs to config section 'network'") {
		t.Errorf("wrong section = %s", txt)
	}

	badKind := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section", "key": "encoding", "config": map[string]any{"EnableThrottling": "yes"}, "confirm": true,
	})
	if txt := resultText(t, badKind); !badKind.IsError || !strings.Contains(txt, "expects a boolean") {
		t.Errorf("bad kind = %s", txt)
	}

	pluginTypo := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
		"action": "update_config", "plugin_id": "plug-1", "config": map[string]any{"AutoSkp": true}, "confirm": true,
	})
	if txt := resultText(t, pluginTypo); !pluginTypo.IsError || !strings.Contains(txt, "Did you mean 'AutoSkip'?") {
		t.Errorf("plugin typo = %s", txt)
	}

	if posts != 0 {
		t.Errorf("posts = %d, want 0 when patches are invalid", posts)
	}

	// LoginDisclaimer is omitted from GET /System/Configuration/branding when unset, yet valid.
	validNullable := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section", "key": "branding", "config": map[string]any{"LoginDisclaimer": "Authorized users only"},
	})
	if txt := resultText(t, validNullable); validNullable.IsError || !strings.Contains(txt, "CONFIRMATION REQUIRED") || !strings.Contains(txt, `LoginDisclaimer: "Authorized users only"`) {
		t.Errorf("valid nullable branding field = %s", txt)
	}
}

func TestPlugins_ListPackagesVersionsUpdatesRepoFilterAndConfig404(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/System/Info":
				return jsonInto(map[string]any{"Version": "12.4.0"}, dest)
			case "/Repositories":
				return jsonInto([]map[string]any{
					{"Name": "Jellyfin Stable", "Url": "https://repo.jellyfin.org/files/plugin/manifest.json", "Enabled": true},
					{"Name": "Intro Detector Repo", "Url": "https://plugins.example.com/intro/manifest.json", "Enabled": true},
					{"Name": "Dead Mirror", "Url": "https://dead.example.com/manifest.json", "Enabled": true},
				}, dest)
			case "/Plugins":
				return jsonInto([]map[string]any{
					{
						"Id":                    "c83d86bba1e04c35a113e2101cf4ee6b",
						"Name":                  "Intro Detector",
						"Version":               "12.0.6.0",
						"Status":                "Active",
						"CanUninstall":          true,
						"ConfigurationFileName": "IntroDetector.xml",
					},
					{
						"Id":                    "71552a5a5c5c4350a2aeebe451a30173",
						"Name":                  "Webhook Notifier",
						"Version":               "18.0.0.0",
						"Status":                "Disabled",
						"CanUninstall":          true,
						"ConfigurationFileName": nil,
					},
					{
						"Id":                    "b8715ed16c4745289ad3f72deb539cd4",
						"Name":                  "Built-in Provider",
						"Version":               "12.4.0.0",
						"Status":                "Active",
						"CanUninstall":          false,
						"ConfigurationFileName": "BuiltIn.xml",
					},
				}, dest)
			case "/Packages":
				return jsonInto([]map[string]any{
					{
						"name":        "Intro Detector",
						"guid":        "c83d86bb-a1e0-4c35-a113-e2101cf4ee6b",
						"category":    "MoviesAndShows",
						"owner":       "Community",
						"overview":    "Detect episode intros automatically",
						"description": "Analyzes audio streams to detect television episode introductions across seasons without cutting midword when descriptions grow very long and exceed one hundred fifty characters cleanly.",
						"versions": []map[string]any{
							{
								"version":        "13.0.0.0",
								"targetAbi":      "13.0.0.0",
								"repositoryName": "Intro Detector Repo",
								"repositoryUrl":  "https://plugins.example.com/intro/manifest.json",
								"timestamp":      "2026-11-21T12:00:00Z",
								"changelog":      "Future ABI build",
							},
							{
								"version":        "12.0.7.0",
								"targetAbi":      "12.4.0.0",
								"repositoryName": "Intro Detector Repo",
								"repositoryUrl":  "https://plugins.example.com/intro/manifest.json",
								"timestamp":      "2026-11-20T12:00:00Z",
								"changelog":      "Compatible update",
							},
							{
								"version":        "12.0.6.0",
								"targetAbi":      "12.2.0.0",
								"repositoryName": "Intro Detector Repo",
								"repositoryUrl":  "https://plugins.example.com/intro/manifest.json",
								"timestamp":      "2026-10-20T12:00:00Z",
							},
							{
								"version":        "12.0.5.0",
								"targetAbi":      "12.1.0.0",
								"repositoryName": "Intro Detector Repo",
								"repositoryUrl":  "https://plugins.example.com/intro/manifest.json",
								"timestamp":      "2026-10-01T12:00:00Z",
								"changelog":      "Prior rollback target",
							},
						},
					},
					{
						"name":        "Shelf Catalog",
						"guid":        "9c4e63f1031b4f25988b4f7d78a8b53e",
						"category":    "Books",
						"owner":       "Jellyfin",
						"overview":    "Book metadata provider",
						"description": "Book metadata provider",
						"versions": []map[string]any{
							{
								"version":        "5.0.0.0",
								"targetAbi":      "10.11.0.0",
								"repositoryName": "Jellyfin Stable",
								"repositoryUrl":  "https://repo.jellyfin.org/files/plugin/manifest.json",
							},
						},
					},
				}, dest)
			default:
				return &jf.APIError{StatusCode: 404, Body: "Not Found"}
			}
		},
	}

	t.Run("list keeps compact id, name, version, and status fields", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "list"})
		txt := resultText(t, res)
		if res.IsError || !strings.Contains(txt, `"name":"Intro Detector"`) || !strings.Contains(txt, `"status":"Active"`) {
			t.Fatalf("unexpected list output: %s", txt)
		}
	})

	t.Run("list_packages joins installed plugins, filters incompatible ABI for update_available, reports previous_version, and counts packages per repo", func(t *testing.T) {
		for _, toolsets := range []string{"", "monitor-server"} {
			res := callTool(t, mc, toolsets, "jellyfin_plugins", map[string]any{"action": "list_packages"})
			txt := resultText(t, res)
			if res.IsError {
				t.Fatalf("toolsets=%q unexpected error: %s", toolsets, txt)
			}
			for _, want := range []string{
				`"server_version":"12.4.0"`,
				`"latest_version":"13.0.0.0"`,
				`"latest_compatible_version":"12.0.7.0"`,
				`"installed":true`,
				`"installed_version":"12.0.6.0"`,
				`"update_available":true`,
				`"previous_version":"12.0.5.0"`,
				`"Intro Detector (Active): 12.0.6.0 -\u003e 12.0.7.0`,
				`"Built-in Provider 12.4.0.0 (built into server)"`,
				`0 packages returned in /Packages`,
			} {
				if !strings.Contains(txt, want) {
					t.Errorf("toolsets=%q missing %q in %s", toolsets, want, txt)
				}
			}
			if strings.Contains(txt, "midword when descriptions grow very long and exceed one") {
				t.Errorf("expected word-boundary truncation, got: %s", txt)
			}

			repoFiltered := callTool(t, mc, toolsets, "jellyfin_plugins", map[string]any{
				"action":         "list_packages",
				"repository_url": "https://plugins.example.com/intro/manifest.json",
			})
			repoTxt := resultText(t, repoFiltered)
			if repoFiltered.IsError || !strings.Contains(repoTxt, "(1 package(s))") || strings.Contains(repoTxt, "Shelf Catalog") || strings.Contains(repoTxt, "total_catalog_count") {
				t.Errorf("toolsets=%q unexpected repo filter output: %s", toolsets, repoTxt)
			}

			pkgFiltered := callTool(t, mc, toolsets, "jellyfin_plugins", map[string]any{
				"action":       "list_packages",
				"package_name": "intro detector",
			})
			pkgTxt := resultText(t, pkgFiltered)
			if pkgFiltered.IsError || !strings.Contains(pkgTxt, `"Prior rollback target"`) || !strings.Contains(pkgTxt, `"rollback_note"`) {
				t.Errorf("toolsets=%q expected full version changelog and rollback_note on package_name filter, got: %s", toolsets, pkgTxt)
			}
		}
	})

	t.Run("get_config 404 distinguishes installed plugin with no settings from unknown plugin ID", func(t *testing.T) {
		noCfg := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action":    "get_config",
			"plugin_id": "71552a5a5c5c4350a2aeebe451a30173",
		})
		if !noCfg.IsError || !strings.Contains(resultText(t, noCfg), "has no configuration settings") {
			t.Errorf("expected no-settings error, got: %s", resultText(t, noCfg))
		}
		unknown := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action":    "get_config",
			"plugin_id": "00000000000000000000000000000000",
		})
		if !unknown.IsError || !strings.Contains(resultText(t, unknown), "No installed plugin has ID") {
			t.Errorf("expected unknown plugin ID error, got: %s", resultText(t, unknown))
		}
	})
}

func TestServer_TasksConfigPowerAndValidation(t *testing.T) {
	inZone(t, time.UTC)
	const (
		scanID      = "7738148ffcd07979c7ceb148e06b3aed"
		trickplayID = "64f5f44cd30dc273cb9890205473bbcc"
		neverRunID  = "ebb6e58c4e9a8f5d1f77ab6ddefb3143"
	)

	var posts []postCall
	var deletes []string
	scanState := "Idle"
	delErr := error(nil)

	taskFixtures := func() []map[string]any {
		return []map[string]any{
			{
				"Id":       scanID,
				"Key":      "RefreshLibrary",
				"Name":     "Scan Media Library",
				"State":    scanState,
				"Category": "Library",
				"IsHidden": false,
				"Triggers": []map[string]any{
					{"Type": "DailyTrigger", "TimeOfDayTicks": float64(3600 * 10_000_000)},
				},
				"LastExecutionResult": map[string]any{
					"Status":       "Completed",
					"StartTimeUtc": "2026-11-22T01:00:00Z",
					"EndTimeUtc":   "2026-11-22T01:02:00Z",
				},
			},
			{
				"Id":                        trickplayID,
				"Key":                       "RefreshTrickplayImages",
				"Name":                      "Generate Trickplay Images",
				"State":                     "Running",
				"CurrentProgressPercentage": 42.66,
				"Category":                  "Library",
				"IsHidden":                  false,
				"Triggers": []map[string]any{
					{"Type": "DailyTrigger", "TimeOfDayTicks": float64(3 * 3600 * 10_000_000), "MaxRuntimeTicks": float64(2 * 3600 * 10_000_000)},
				},
				"LastExecutionResult": map[string]any{
					"Status":           "Failed",
					"StartTimeUtc":     "2026-11-21T03:00:00Z",
					"EndTimeUtc":       "2026-11-21T03:05:00Z",
					"ErrorMessage":     "ffmpeg exited with status 1",
					"LongErrorMessage": "System.InvalidOperationException: encoder<qsv> & init failed\n   at Jellyfin.Server.Implementations.Trickplay.Run()\n   at System.Threading.Tasks.Task.InnerInvoke()",
				},
			},
			{
				"Id":       neverRunID,
				"Key":      "MoveTrickplayImages",
				"Name":     "Migrate Trickplay Image Location",
				"State":    "Idle",
				"Category": "Maintenance",
				"IsHidden": true,
				"Triggers": []map[string]any{},
			},
		}
	}

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/System/Configuration":
				return jsonInto(map[string]any{"ServerName": "Studio Box", "QuickConnectAvailable": false}, dest)
			case "/System/Configuration/encoding":
				return jsonInto(map[string]any{
					"HardwareAccelerationType":       "qsv",
					"EnableHardwareEncoding":         true,
					"QsvDevice":                      "/dev/dri/renderD128",
					"HardwareDecodingCodecs":         []string{"h264", "hevc"},
					"EnableDecodingColorDepth10Hevc": true,
					"EnableEnhancedNvdecDecoder":     true,
				}, dest)
			case "/System/Configuration/network":
				return jsonInto(map[string]any{"EnableHttps": false, "InternalHttpPort": float64(8096)}, dest)
			case "/System/Configuration/database":
				return jsonInto(map[string]any{}, dest)
			case "/System/Info":
				return jsonInto(map[string]any{"Version": "12.4.0", "HasPendingRestart": true}, dest)
			case "/Sessions":
				return jsonInto([]map[string]any{
					{"Id": "s1", "NowPlayingItem": map[string]any{"Name": "Harbor Lights"}},
					{"Id": "s2"},
				}, dest)
			case "/ScheduledTasks":
				return jsonInto(taskFixtures(), dest)
			case "/ScheduledTasks/" + scanID:
				return jsonInto(taskFixtures()[0], dest)
			case "/ScheduledTasks/" + trickplayID:
				return jsonInto(taskFixtures()[1], dest)
			case "/ScheduledTasks/" + neverRunID:
				return jsonInto(taskFixtures()[2], dest)
			default:
				return &jf.APIError{StatusCode: 404, Body: "Not Found"}
			}
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: params, body: body})
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			deletes = append(deletes, endpoint)
			return delErr
		},
	}

	t.Run("get_config states excluded sections and encoding read summarizes active hwaccel", func(t *testing.T) {
		rootText := resultText(t, callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "get_config"}))
		for _, want := range []string{"excludes the 7 named sections encoding, network, branding, metadata, livetv, xbmcmetadata, and database", `"ServerName":"Studio Box"`} {
			if !strings.Contains(rootText, want) {
				t.Errorf("get_config missing %q: %s", want, rootText)
			}
		}
		encText := resultText(t, callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "get_config_section", "key": "encoding"}))
		for _, want := range []string{"hardware acceleration=qsv", "10-bit HEVC", "other backend fields such as VaapiDevice and EnableEnhancedNvdecDecoder are unused"} {
			if !strings.Contains(encText, want) {
				t.Errorf("encoding section missing %q: %s", want, encText)
			}
		}
		typoSec := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "get_config_section", "key": "xbcmetadata"})
		if !typoSec.IsError || !strings.Contains(resultText(t, typoSec), `did you mean "xbmcmetadata"?`) {
			t.Errorf("expected section key typo suggestion, got: %s", resultText(t, typoSec))
		}
		inferredPreview := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "update_config_section",
			"config": map[string]any{"EnableThrottling": true},
		})
		if inferredPreview.IsError || !strings.Contains(resultText(t, inferredPreview), "Update server 'encoding' configuration section?") {
			t.Errorf("expected unambiguous section inference, got: %s", resultText(t, inferredPreview))
		}
	})

	t.Run("stray params, mixed root+section rejection, root ServerConfiguration write, directory check, empty section, and network lockout warning", func(t *testing.T) {
		stray := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "list_tasks", "key": "encoding"})
		if !stray.IsError || !strings.Contains(resultText(t, stray), "do not apply to action 'list_tasks'") {
			t.Errorf("expected stray param error, got: %s", resultText(t, stray))
		}
		mixedKey := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "update_config_section",
			"config": map[string]any{"ServerName": "Theater", "EncodingThreadCount": float64(4)},
		})
		if !mixedKey.IsError || !strings.Contains(resultText(t, mixedKey), "ServerName") || !strings.Contains(resultText(t, mixedKey), "key='root'") || !strings.Contains(resultText(t, mixedKey), "key='encoding'") {
			t.Errorf("expected mixed root+section classification, got: %s", resultText(t, mixedKey))
		}
		rootPreview := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "update_config_section", "key": "server", "config": map[string]any{"ServerName": "Theater", "QuickConnectAvailable": true},
		})
		if rootPreview.IsError || !strings.Contains(resultText(t, rootPreview), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, rootPreview), `ServerName: "Studio Box" -> "Theater"`) {
			t.Errorf("expected root configuration preview, got: %s", resultText(t, rootPreview))
		}
		emptySec := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "update_config_section", "key": "database", "config": map[string]any{"DatabaseType": "Jellyfin-SQLite"},
		})
		if !emptySec.IsError || !strings.Contains(resultText(t, emptySec), "empty configuration object") {
			t.Errorf("expected empty section guard, got: %s", resultText(t, emptySec))
		}
		netGate := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "update_config_section", "key": "network", "config": map[string]any{"EnableHttps": true},
		})
		if netGate.IsError || !strings.Contains(resultText(t, netGate), "lock out remote or HTTP clients") {
			t.Errorf("expected network lockout warning, got: %s", resultText(t, netGate))
		}
	})

	t.Run("list_tasks reports status counts, never_run, hidden, schedule, progress, and last_error", func(t *testing.T) {
		txt := resultText(t, callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "list_tasks"}))
		for _, want := range []string{
			"3 total, unfiltered list",
			"last run: 1 completed, 1 failed, 1 never run",
			"schedule: 2 automatic with enabled=true, 1 manual-only with enabled=false; 1 hidden",
			`"enabled":true`,
			`"enabled":false`,
			`"last_status":"never_run"`,
			`"is_hidden":true`,
			`"progress_pct":42.7`,
			`"last_error":"ffmpeg exited with status 1"`,
			`"schedule":"daily at 03:00 (max runtime 2 hours)"`,
		} {
			if !strings.Contains(txt, want) {
				t.Errorf("list_tasks missing %q: %s", want, txt)
			}
		}
	})

	t.Run("get_task resolves by name and key, trims stack trace, and skips HTML escaping", func(t *testing.T) {
		byName := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "get_task", "task_id": "generate trickplay images"})
		txt := resultText(t, byName)
		if byName.IsError {
			t.Fatalf("get_task by name failed: %s", txt)
		}
		for _, want := range []string{
			`"schedule_summary":"daily at 03:00 (max runtime 2 hours)"`,
			`"max_runtime":"2 hours"`,
			`encoder<qsv> & init failed`,
		} {
			if !strings.Contains(txt, want) {
				t.Errorf("get_task missing %q: %s", want, txt)
			}
		}
		if strings.Contains(txt, `\u003c`) || strings.Contains(txt, "InnerInvoke") {
			t.Errorf("expected unescaped single-line LongErrorMessage, got: %s", txt)
		}
		notFound := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "get_task", "task_id": "nonexistent-task"})
		if !notFound.IsError || !strings.Contains(resultText(t, notFound), "list_tasks") {
			t.Errorf("expected 404 hint to list_tasks, got: %s", resultText(t, notFound))
		}
	})

	t.Run("start_task resolves by name, guards already-running tasks, and names get_task follow-up", func(t *testing.T) {
		posts = nil
		already := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "start_task", "task_id": "RefreshTrickplayImages"})
		if already.IsError || !strings.Contains(resultText(t, already), "already Running") || len(posts) != 0 {
			t.Errorf("expected already-running guard with 0 posts, got: %s (posts=%d)", resultText(t, already), len(posts))
		}
		started := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "start_task", "task_id": "Scan Media Library"})
		if started.IsError || len(posts) != 1 || posts[0].endpoint != "/ScheduledTasks/Running/"+scanID || !strings.Contains(resultText(t, started), "Call get_task") {
			t.Errorf("unexpected start_task result: %s (posts=%v)", resultText(t, started), posts)
		}
	})

	t.Run("stop_task gates running cancellations and handles idle, cancelling, and finish-first races", func(t *testing.T) {
		deletes = nil
		idleStop := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "stop_task", "task_id": "Scan Media Library"})
		if idleStop.IsError || !strings.Contains(resultText(t, idleStop), "nothing to stop") || len(deletes) != 0 {
			t.Errorf("idle stop = %s", resultText(t, idleStop))
		}

		scanState = "Cancelling"
		cancellingStop := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "stop_task", "task_id": "Scan Media Library"})
		if cancellingStop.IsError || !strings.Contains(resultText(t, cancellingStop), "already requested") {
			t.Errorf("cancelling stop = %s", resultText(t, cancellingStop))
		}

		scanState = "Running"
		preview := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "stop_task", "task_id": "Scan Media Library"})
		if preview.IsError || !strings.Contains(resultText(t, preview), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, preview), "next run starts over") {
			t.Errorf("stop_task preview = %s", resultText(t, preview))
		}
		stopped := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "stop_task", "task_id": "Scan Media Library", "confirm": true})
		if stopped.IsError || len(deletes) != 1 || deletes[0] != "/ScheduledTasks/Running/"+scanID || !strings.Contains(resultText(t, stopped), "Cancellation requested") {
			t.Errorf("stop_task confirmed = %s (deletes=%v)", resultText(t, stopped), deletes)
		}

		// Finish-first race: DELETE returns 500 after task already transitioned back to Idle.
		delErr = &jf.APIError{StatusCode: 500, Body: "Task not running"}
		delFuncOrig := mc.delFunc
		mc.delFunc = func(ctx context.Context, endpoint string, params url.Values) error {
			scanState = "Idle"
			return delFuncOrig(ctx, endpoint, params)
		}
		racePreview := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "stop_task", "task_id": "RefreshTrickplayImages"})
		if racePreview.IsError {
			t.Fatalf("race preview error: %s", resultText(t, racePreview))
		}
		scanState = "Running"
		_ = callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "stop_task", "task_id": scanID})
		raceDone := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": "stop_task", "task_id": scanID, "confirm": true})
		if raceDone.IsError || !strings.Contains(resultText(t, raceDone), "finished before cancellation") {
			t.Errorf("expected benign finish-first race result, got: %s", resultText(t, raceDone))
		}
		mc.delFunc = delFuncOrig
		delErr = nil
	})

	t.Run("set_task_triggers validates trigger types, supports shorthand durations, warns on dropped cap, and resolves before gate", func(t *testing.T) {
		for _, bad := range []any{
			[]any{map[string]any{"Type": "HourlyTrigger"}},
			[]any{map[string]any{"Type": "DailyTrigger", "TimeOfDayTicks": float64(-10)}},
			[]any{map[string]any{"Type": "DailyTrigger", "TimeOfDayTicks": float64(25 * 3600 * 10_000_000)}},
			[]any{map[string]any{"Type": "WeeklyTrigger", "DayOfWeek": "Funday", "TimeOfDayTicks": "03:00"}},
			[]any{map[string]any{"Type": "IntervalTrigger", "IntervalTicks": float64(0)}},
			[]any{map[string]any{"Type": "StartupTrigger", "TimeOfDayTicks": "01:00"}},
			[]any{map[string]any{"Type": "DailyTrigger", "TimeOfDayTicks": "04:00", "MaxRuntimeTicks": float64(0)}},
			[]any{map[string]any{"Type": "DailyTrigger", "TimeOfDayTicks": "04:00", "UnknownKey": true}},
		} {
			res := callTool(t, mc, "", "jellyfin_server", map[string]any{
				"action": "set_task_triggers", "task_id": "Generate Trickplay Images", "triggers": bad, "confirm": true,
			})
			if !res.IsError {
				t.Errorf("expected trigger validation error for %v, got: %s", bad, resultText(t, res))
			}
		}

		badTask := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "set_task_triggers", "task_id": "no-such-task", "triggers": []any{},
		})
		if !badTask.IsError || strings.Contains(resultText(t, badTask), "CONFIRMATION REQUIRED") {
			t.Errorf("expected bad task_id to fail before gate, got: %s", resultText(t, badTask))
		}

		dropCap := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action":   "set_task_triggers",
			"task_id":  "Generate Trickplay Images",
			"triggers": []any{map[string]any{"Type": "DailyTrigger", "TimeOfDayTicks": "04:00"}},
		})
		if dropCap.IsError || !strings.Contains(resultText(t, dropCap), "Current schedule: daily at 03:00 (max runtime 2 hours)") || !strings.Contains(resultText(t, dropCap), "remove the current max runtime cap") {
			t.Errorf("expected dropped-cap warning in preview, got: %s", resultText(t, dropCap))
		}

		posts = nil
		allTypes := []any{
			map[string]any{"Type": "DailyTrigger", "TimeOfDayTicks": "04:00", "MaxRuntimeTicks": "2h"},
			map[string]any{"Type": "WeeklyTrigger", "DayOfWeek": "sunday", "TimeOfDayTicks": "05:30"},
			map[string]any{"Type": "IntervalTrigger", "IntervalTicks": "45m"},
			map[string]any{"Type": "StartupTrigger"},
		}
		gateRes := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "set_task_triggers", "task_id": "Generate Trickplay Images", "triggers": allTypes,
		})
		gateTxt := resultText(t, gateRes)
		for _, want := range []string{"daily at 04:00 (max runtime 2 hours)", "weekly on Sunday at 05:30", "every 45 minutes", "at server startup"} {
			if !strings.Contains(gateTxt, want) {
				t.Errorf("trigger preview missing %q: %s", want, gateTxt)
			}
		}
		applyRes := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "set_task_triggers", "task_id": "Generate Trickplay Images", "triggers": allTypes, "confirm": true,
		})
		if applyRes.IsError || len(posts) != 1 || posts[0].endpoint != "/ScheduledTasks/"+trickplayID+"/Triggers" {
			t.Fatalf("set_task_triggers apply = %s (posts=%v)", resultText(t, applyRes), posts)
		}
		if !strings.Contains(resultText(t, applyRes), "max runtime 2 hours") {
			t.Errorf("expected updated schedule echoed in result, got: %s", resultText(t, applyRes))
		}
	})

	t.Run("restart and shutdown include active session counts and execute on confirm", func(t *testing.T) {
		posts = nil
		for _, act := range []string{"restart", "shutdown"} {
			prev := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": act})
			if prev.IsError || !strings.Contains(resultText(t, prev), "Active sessions right now: 2 (1 actively playing media)") {
				t.Errorf("%s preview = %s", act, resultText(t, prev))
			}
			done := callTool(t, mc, "", "jellyfin_server", map[string]any{"action": act, "confirm": true})
			if done.IsError {
				t.Errorf("%s confirm = %s", act, resultText(t, done))
			}
		}
		if len(posts) != 2 || posts[0].endpoint != "/System/Restart" || posts[1].endpoint != "/System/Shutdown" {
			t.Errorf("power posts = %v", posts)
		}
	})
}

func TestDevices_ListFiltersRenameDeleteAPIKeysAndReadOnlyProjection(t *testing.T) {
	inZone(t, time.UTC)
	now := time.Now().UTC()
	recentTS := now.Add(-48 * time.Hour).Format(time.RFC3339)
	staleTS := now.Add(-120 * 24 * time.Hour).Format(time.RFC3339)

	const (
		viewerUID = "c6e16c23649e4efe9367df9871d55d42"
		selfKey   = "0123456789abcdef0123456789abself"
		dupOldKey = "0123456789abcdef0123456789ab1111"
		dupNewKey = "0123456789abcdef0123456789ab2222"
		mintedKey = "0123456789abcdef0123456789ab9999"
	)
	t.Setenv("JELLYFIN_API_KEY", selfKey)

	keys := []map[string]any{
		{
			"AccessToken":      selfKey,
			"AppName":          "jellyfin-mcp",
			"DateCreated":      "2026-01-10T08:00:00.0000000Z",
			"DateLastActivity": recentTS,
			"IsActive":         false,
		},
		{
			"AccessToken":      dupOldKey,
			"AppName":          "Harbor Sync",
			"DateCreated":      "2026-02-01T10:00:00.0000000Z",
			"DateLastActivity": "0001-01-01T00:00:00.0000000Z",
			"IsActive":         false,
		},
		{
			"AccessToken":      dupNewKey,
			"AppName":          "Harbor Sync",
			"DateCreated":      "2026-06-15T14:30:00.0000000Z",
			"DateLastActivity": staleTS,
			"IsActive":         false,
		},
	}

	devices := []map[string]any{
		{
			"Id":               "living-room-tv-1",
			"Name":             "Stream Box",
			"CustomName":       "Living Room TV",
			"AppName":          "Jellyfin Android TV",
			"AppVersion":       "0.18.4",
			"LastUserName":     "viewer",
			"LastUserId":       viewerUID,
			"DateLastActivity": recentTS,
		},
		{
			"Id":               "attic-stick-1",
			"Name":             "Stream Stick",
			"AppName":          "Jellyfin Stick",
			"AppVersion":       "2.1.0",
			"LastUserName":     "viewer",
			"LastUserId":       viewerUID,
			"DateLastActivity": staleTS,
		},
		{
			"Id":               "never-used-box-1",
			"Name":             "Guest Stick",
			"AppName":          "Jellyfin TV App",
			"AppVersion":       "0.17.0",
			"LastUserName":     "",
			"DateLastActivity": "0001-01-01T00:00:00.0000000Z",
		},
	}

	var (
		lastDevicesParams url.Values
		infoCalls         int
		deletedIDs        []string
		postedOpts        map[string]any
		revokedEndpoints  []string
	)

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": viewerUID, "Name": "viewer", "Policy": map[string]any{"IsAdministrator": false}},
				}, dest)
			case "/Devices":
				lastDevicesParams = params
				// Simulate Jellyfin's EnableAllDevices policy quirk: /Devices returns all
				// server devices even when userId is passed, so handleDevicesList must filter locally.
				return jsonInto(map[string]any{"Items": devices}, dest)
			case "/Devices/Info":
				infoCalls++
				id := params.Get("id")
				for _, d := range devices {
					if d["Id"] == id {
						return jsonInto(d, dest)
					}
				}
				return &jf.APIError{StatusCode: 404, Body: "Not Found"}
			case "/Devices/Options":
				return jsonInto(map[string]any{"DeviceId": params.Get("id"), "CustomName": "Living Room TV"}, dest)
			case "/Sessions":
				return jsonInto([]map[string]any{
					{
						"Id":             "sess-live-1",
						"DeviceId":       "living-room-tv-1",
						"UserName":       "viewer",
						"NowPlayingItem": map[string]any{"Name": "Copper Tide"},
						"PlayState":      map[string]any{"IsPaused": false},
					},
				}, dest)
			case "/Auth/Keys":
				return jsonInto(map[string]any{"Items": keys}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			switch endpoint {
			case "/Devices/Options":
				postedOpts, _ = bodyShape(t, body).(map[string]any)
			case "/Auth/Keys":
				keys = append(keys, map[string]any{
					"AccessToken":      mintedKey,
					"AppName":          params.Get("app"),
					"DateCreated":      "2026-11-24T04:00:00.0000000Z",
					"DateLastActivity": "0001-01-01T00:00:00.0000000Z",
				})
			}
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, params url.Values) error {
			if endpoint == "/Devices" {
				deletedIDs = append(deletedIDs, params["id"]...)
			} else if strings.HasPrefix(endpoint, "/Auth/Keys/") {
				revokedEndpoints = append(revokedEndpoints, endpoint)
			}
			return nil
		},
	}

	t.Run("list filters, custom name, days=0 all-time, inactive_days, user_id, and input validation", func(t *testing.T) {
		defText := resultText(t, callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "list"}))
		for _, want := range []string{
			`"name":"Living Room TV"`,
			`"reported_name":"Stream Box"`,
			"2 older or undated outside 30-day window omitted",
		} {
			if !strings.Contains(defText, want) {
				t.Errorf("default list missing %q: %s", want, defText)
			}
		}
		if strings.Contains(defText, "attic-stick-1") || strings.Contains(defText, "never-used-box-1") {
			t.Errorf("default 30-day list leaked stale/undated devices: %s", defText)
		}

		allText := resultText(t, callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "list", "days": 0}))
		for _, want := range []string{"living-room-tv-1", "attic-stick-1", "never-used-box-1", `"last_activity":null`} {
			if !strings.Contains(allText, want) {
				t.Errorf("days=0 list missing %q: %s", want, allText)
			}
		}
		if strings.Contains(allText, "0001-01-01") {
			t.Errorf("days=0 list leaked 0001-01-01 sentinel: %s", allText)
		}

		staleText := resultText(t, callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "list", "inactive_days": 90}))
		if !strings.Contains(staleText, "attic-stick-1") || !strings.Contains(staleText, "never-used-box-1") || strings.Contains(staleText, "living-room-tv-1") {
			t.Errorf("inactive_days=90 unexpected rows: %s", staleText)
		}

		userText := resultText(t, callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "list", "user_id": "viewer"}))
		if lastDevicesParams.Get("userId") != "" || !strings.Contains(userText, "living-room-tv-1") || !strings.Contains(userText, "attic-stick-1") || strings.Contains(userText, "never-used-box-1") {
			t.Errorf("user_id list failed to filter locally to viewer devices (params=%v): %s", lastDevicesParams, userText)
		}

		nameText := resultText(t, callTool(t, mc, "", "jellyfin_devices", map[string]any{"action": "list", "days": 0, "name": "stream android"}))
		if !strings.Contains(nameText, "living-room-tv-1") || strings.Contains(nameText, "attic-stick-1") {
			t.Errorf("multi-token name filter missed reported_name+app_name match: %s", nameText)
		}

		for _, bad := range []map[string]any{
			{"action": "list", "days": -5},
			{"action": "list", "inactive_days": 0},
			{"action": "list", "days": 30, "inactive_days": 90},
			{"action": "list", "app_name": "stray"},
		} {
			res := callTool(t, mc, "", "jellyfin_devices", bad)
			if !res.IsError {
				t.Errorf("expected isError for %v, got: %s", bad, resultText(t, res))
			}
		}
	})

	t.Run("rename validates 404 before gate, previews, and updates CustomName", func(t *testing.T) {
		miss := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "rename", "device_id": "missing-dev", "new_name": "Kitchen TV",
		})
		if !miss.IsError || !strings.Contains(resultText(t, miss), "No device has ID 'missing-dev'") {
			t.Errorf("rename 404 = %s", resultText(t, miss))
		}

		noop := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "rename", "device_id": "living-room-tv-1", "new_name": "Living Room TV",
		})
		if noop.IsError || !strings.Contains(resultText(t, noop), "already uses display name") {
			t.Errorf("rename noop = %s", resultText(t, noop))
		}

		prev := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "rename", "device_id": "living-room-tv-1", "new_name": "Family Room TV",
		})
		if prev.IsError || !strings.Contains(resultText(t, prev), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, prev), "Family Room TV") {
			t.Errorf("rename preview = %s", resultText(t, prev))
		}

		done := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "rename", "device_id": "living-room-tv-1", "new_name": "Family Room TV", "confirm": true,
		})
		if done.IsError || postedOpts["CustomName"] != "Family Room TV" || !strings.Contains(resultText(t, done), "Stream Box") {
			t.Errorf("rename apply = %s (opts=%v)", resultText(t, done), postedOpts)
		}
	})

	t.Run("delete checks 404 before gate, includes live session and activity details, and supports batch device_ids", func(t *testing.T) {
		miss := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "delete", "device_id": "no-such-device",
		})
		if !miss.IsError || !strings.Contains(resultText(t, miss), "No device has ID 'no-such-device'") || strings.Contains(resultText(t, miss), "CONFIRMATION REQUIRED") {
			t.Errorf("delete 404 = %s", resultText(t, miss))
		}

		prev := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "delete", "device_id": "  living-room-tv-1  ",
		})
		prevText := resultText(t, prev)
		for _, want := range []string{
			"Living Room TV",
			"Stream Box",
			"Jellyfin Android TV 0.18.4",
			"last user 'viewer'",
			"live session active (viewer playing 'Copper Tide')",
			"does not block future sign-ins",
			"cannot be undone",
		} {
			if !strings.Contains(prevText, want) {
				t.Errorf("delete preview missing %q: %s", want, prevText)
			}
		}

		infoCalls = 0
		deletedIDs = nil
		done := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action":     "delete",
			"device_ids": []string{"living-room-tv-1", "attic-stick-1"},
			"confirm":    true,
		})
		if done.IsError || !slices.Equal(deletedIDs, []string{"living-room-tv-1", "attic-stick-1"}) {
			t.Errorf("batch delete = %s (deleted=%v)", resultText(t, done), deletedIDs)
		}
		if infoCalls != 2 {
			t.Errorf("expected 1 /Devices/Info fetch per target device (2 total), got %d", infoCalls)
		}
	})

	t.Run("api_keys masks to last 4, reports null last_activity and this_server, create reads back tail, and revoke disambiguates duplicates", func(t *testing.T) {
		keysRes := callTool(t, mc, "monitor-server", "jellyfin_devices", map[string]any{"action": "api_keys"})
		keysText := resultText(t, keysRes)
		if keysRes.IsError {
			t.Fatalf("api_keys RO error: %s", keysText)
		}
		for _, secret := range []string{selfKey, dupOldKey, dupNewKey, "0123"} {
			if strings.Contains(keysText, secret) {
				t.Errorf("api_keys leaked prefix or full secret %q: %s", secret, keysText)
			}
		}
		for _, want := range []string{`"...self"`, `"...1111"`, `"...2222"`, `"this_server":true`, `"last_activity":null`} {
			if !strings.Contains(keysText, want) {
				t.Errorf("api_keys missing %q: %s", want, keysText)
			}
		}
		if strings.Contains(keysText, "0001-01-01") {
			t.Errorf("api_keys leaked 0001-01-01 sentinel: %s", keysText)
		}

		// Read-only mode blocks write actions.
		roWrite := callTool(t, mc, "monitor-server", "jellyfin_devices", map[string]any{"action": "create_api_key", "app_name": "Blocked"})
		if !roWrite.IsError {
			t.Errorf("expected RO mode to reject create_api_key: %s", resultText(t, roWrite))
		}

		// Creating an API key with an existing app_name warns in preview, then reads back masked tail + created timestamp.
		dupPrev := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "create_api_key", "app_name": "harbor sync",
		})
		if dupPrev.IsError || !strings.Contains(resultText(t, dupPrev), "2 existing API key(s)") || !strings.Contains(resultText(t, dupPrev), "never expires") {
			t.Errorf("duplicate create preview = %s", resultText(t, dupPrev))
		}

		created := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "create_api_key", "app_name": "Signal Monitor", "confirm": true,
		})
		createdText := resultText(t, created)
		for _, want := range []string{"...9999", "2026-11-24T04:00:00Z", "Dashboard -> Administration -> API Keys"} {
			if created.IsError || !strings.Contains(createdText, want) {
				t.Errorf("create_api_key readback missing %q: %s", want, createdText)
			}
		}
		if strings.Contains(createdText, mintedKey) {
			t.Errorf("create_api_key leaked full token: %s", createdText)
		}

		// Duplicate app_name lists candidates with masked tails and dates, then revokes by masked tail or date_created.
		ambig := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "revoke_api_key", "app_name": "harbor sync", "confirm": true,
		})
		ambigText := resultText(t, ambig)
		for _, want := range []string{"2 API keys are named 'Harbor Sync'", "...1111", "...2222", "retrying with confirm will not help"} {
			if !ambig.IsError || !strings.Contains(ambigText, want) {
				t.Errorf("ambiguous revoke missing %q: %s", want, ambigText)
			}
		}

		revPrev := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "revoke_api_key", "app_name": "harbor sync", "key": "...1111",
		})
		revPrevText := resultText(t, revPrev)
		for _, want := range []string{"created 2026-02-01T10:00:00Z", "last used never", "cannot be undone"} {
			if revPrev.IsError || !strings.Contains(revPrevText, want) {
				t.Errorf("revoke preview missing %q: %s", want, revPrevText)
			}
		}

		revokedEndpoints = nil
		byTail := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "revoke_api_key", "app_name": "harbor sync", "key": "...1111", "confirm": true,
		})
		if byTail.IsError || !slices.Equal(revokedEndpoints, []string{"/Auth/Keys/" + dupOldKey}) {
			t.Errorf("revoke by tail = %s (endpoints=%v)", resultText(t, byTail), revokedEndpoints)
		}

		byDate := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action": "revoke_api_key", "app_name": "harbor sync", "date_created": "2026-06-15", "confirm": true,
		})
		if byDate.IsError || len(revokedEndpoints) != 2 || revokedEndpoints[1] != "/Auth/Keys/"+dupNewKey {
			t.Errorf("revoke by date_created = %s (endpoints=%v)", resultText(t, byDate), revokedEndpoints)
		}
	})
}

func TestPlugins_RedactionLifecycleInstallValidationAndRepos(t *testing.T) {
	const (
		customGUID  = "11111111222233334444555566667777"
		builtinGUID = "aaaaaaaa111122223333444455556666"
		multiGUID   = "bbbbbbbb111122223333444455556666"
		installGUID = "cccccccc111122223333444455556666"
	)

	pluginsState := []map[string]any{
		{
			"Id":                    customGUID,
			"Name":                  "Harbor Subtitles",
			"Version":               "2.1.0.0",
			"Status":                "Disabled",
			"CanUninstall":          true,
			"ConfigurationFileName": "HarborSubtitles.xml",
		},
		{
			"Id":           builtinGUID,
			"Name":         "Catalog Core",
			"Version":      "12.4.0.0",
			"Status":       "Active",
			"CanUninstall": false,
		},
		{
			"Id":           multiGUID,
			"Name":         "Scene Marker",
			"Version":      "4.0.0.0",
			"Status":       "Superseded",
			"CanUninstall": true,
		},
		{
			"Id":           multiGUID,
			"Name":         "Scene Marker",
			"Version":      "4.1.0.0",
			"Status":       "Restart",
			"CanUninstall": true,
		},
	}
	cfgState := map[string]any{
		"Username": "mina",
		"ApiKey":   "plain-secret-key-999",
		"Password": "plain-password-888",
		"Profiles": []any{map[string]any{"Name": "Default"}},
	}
	reposState := []map[string]any{
		{"Name": "Jellyfin Stable", "Url": "https://repo.jellyfin.org/files/plugin/manifest.json", "Enabled": true},
		{"Name": "Harbor Addons", "Url": "https://addons.example.com/manifest.json", "Enabled": true},
	}
	installingState := []map[string]any{
		{"Id": installGUID, "Name": "Theme Sync", "Version": "1.4.0.0"},
	}
	var deletedEndpoints []string
	var posted []postCall
	reposReadErr := false

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Plugins":
				return jsonInto(pluginsState, dest)
			case "/Plugins/" + customGUID + "/Configuration":
				return jsonInto(cfgState, dest)
			case "/Packages":
				return jsonInto([]map[string]any{
					{
						"name":     "Harbor Subtitles",
						"guid":     customGUID,
						"category": "MoviesAndShows",
						"versions": []map[string]any{
							{"version": "2.2.0.0", "targetAbi": "12.0.0.0", "repositoryName": "Harbor Addons", "repositoryUrl": "https://addons.example.com/manifest.json"},
							{"version": "2.0.0.0", "targetAbi": "12.0.0.0", "repositoryName": "Harbor Addons", "repositoryUrl": "https://addons.example.com/manifest.json"},
						},
					},
					{
						"name":     "Theme Sync",
						"guid":     installGUID,
						"category": "General",
						"versions": []map[string]any{
							{"version": "1.4.0.0", "targetAbi": "12.0.0.0", "repositoryName": "Jellyfin Stable", "repositoryUrl": "https://repo.jellyfin.org/files/plugin/manifest.json"},
						},
					},
				}, dest)
			case "/Packages/Installing":
				return jsonInto(installingState, dest)
			case "/Repositories":
				if reposReadErr {
					return &jf.APIError{StatusCode: 500, Body: "read error"}
				}
				return jsonInto(reposState, dest)
			case "/System/Info":
				return jsonInto(map[string]any{"Version": "12.4.0"}, dest)
			default:
				return &jf.APIError{StatusCode: 404, Body: "not found"}
			}
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posted = append(posted, postCall{endpoint: endpoint, params: params, body: body})
			switch endpoint {
			case "/Plugins/" + customGUID + "/2.1.0.0/Enable":
				pluginsState[0]["Status"] = "Restart"
			case "/Plugins/" + builtinGUID + "/12.4.0.0/Disable":
				pluginsState[1]["Status"] = "Disabled"
				return &jf.APIError{StatusCode: 404, Body: "Error processing request."}
			case "/Plugins/" + customGUID + "/Configuration":
				if m, ok := body.(map[string]any); ok {
					cfgState = m
				}
			case "/Repositories":
				if s, ok := body.([]map[string]any); ok {
					reposState = s
				}
			}
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			deletedEndpoints = append(deletedEndpoints, endpoint)
			return nil
		},
	}

	t.Run("list surfaces has_config, can_uninstall, built_in, and Restart status_note", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "list"})
		txt := resultText(t, res)
		for _, want := range []string{`"has_config":true`, `"can_uninstall":false`, `"built_in":true`, `"status_note":"pending server restart"`} {
			if res.IsError || !strings.Contains(txt, want) {
				t.Errorf("list missing %q: %s", want, txt)
			}
		}
	})

	t.Run("get_config redacts secret keys by name or GUID and update_config rejects redacted placeholder", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "get_config", "plugin_id": "harbor subtitles"})
		txt := resultText(t, res)
		if res.IsError || strings.Contains(txt, "plain-secret-key-999") || strings.Contains(txt, "plain-password-888") {
			t.Fatalf("get_config leaked secret: %s", txt)
		}
		for _, want := range []string{`"ApiKey":"(redacted)"`, `"Password":"(redacted)"`, "redacted 2 secret fields: ApiKey, Password"} {
			if !strings.Contains(txt, want) {
				t.Errorf("get_config missing %q: %s", want, txt)
			}
		}

		badPatch := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action":    "update_config",
			"plugin_id": "harbor subtitles",
			"config":    map[string]any{"ApiKey": "(redacted)"},
		})
		if !badPatch.IsError || !strings.Contains(resultText(t, badPatch), "redacted placeholder") {
			t.Errorf("expected redacted placeholder rejection, got: %s", resultText(t, badPatch))
		}

		slicePreview := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action":    "update_config",
			"plugin_id": "harbor subtitles",
			"config":    map[string]any{"Profiles": []any{map[string]any{"Name": "A"}, map[string]any{"Name": "B"}}},
		})
		if slicePreview.IsError || !strings.Contains(resultText(t, slicePreview), "replaces whole list: 1 items -> 2") {
			t.Errorf("expected object-slice replacement note, got: %s", resultText(t, slicePreview))
		}
	})

	t.Run("enable, disable, and uninstall resolve names, single versions, multi-version errors, and built-in rules", func(t *testing.T) {
		unknown := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "disable", "plugin_id": "Harbor Subtitls"})
		if !unknown.IsError || !strings.Contains(resultText(t, unknown), "'Harbor Subtitles'") {
			t.Errorf("expected unknown plugin error with suggestion before gate, got: %s", resultText(t, unknown))
		}

		multi := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "disable", "plugin_id": "Scene Marker"})
		if !multi.IsError || !strings.Contains(resultText(t, multi), "4.0.0.0 (Superseded), 4.1.0.0 (Restart)") {
			t.Errorf("expected multi-version disambiguation, got: %s", resultText(t, multi))
		}

		builtinUninst := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "uninstall", "plugin_id": "Catalog Core"})
		if !builtinUninst.IsError || !strings.Contains(resultText(t, builtinUninst), "use action='disable' instead") {
			t.Errorf("expected built-in uninstall refusal with disable hint, got: %s", resultText(t, builtinUninst))
		}

		// Built-in plugin can still be disabled by name without version when one version is installed.
		disPrev := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "disable", "plugin_id": "Catalog Core"})
		if disPrev.IsError || !strings.Contains(resultText(t, disPrev), "Disable plugin 'Catalog Core' (version 12.4.0.0)?") {
			t.Fatalf("expected built-in disable preview, got: %s", resultText(t, disPrev))
		}
		disApp := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "disable", "plugin_id": "Catalog Core", "confirm": true})
		if disApp.IsError || !strings.Contains(resultText(t, disApp), "status: Active -> Disabled") {
			t.Errorf("expected disable readback, got: %s", resultText(t, disApp))
		}

		enRes := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "enable", "plugin_id": "Harbor Subtitles"})
		if enRes.IsError || !strings.Contains(resultText(t, enRes), "status: Disabled -> Restart") {
			t.Errorf("expected enable by name with readback, got: %s", resultText(t, enRes))
		}
	})

	t.Run("install validates catalog, suggests typos, and gates installed replacements under --disable-destructive", func(t *testing.T) {
		typo := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "install", "package_name": "Theme Synk"})
		if !typo.IsError || !strings.Contains(resultText(t, typo), "'Theme Sync'") {
			t.Errorf("expected typo suggestion pre-gate, got: %s", resultText(t, typo))
		}

		badVer := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "install", "package_name": "Theme Sync", "version": "9.9.9.9"})
		if !badVer.IsError || !strings.Contains(resultText(t, badVer), "available versions: 1.4.0.0") {
			t.Errorf("expected missing version error, got: %s", resultText(t, badVer))
		}

		newPrev := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "install", "package_name": "Theme Sync", "assembly_guid": installGUID})
		if newPrev.IsError || !strings.Contains(resultText(t, newPrev), "Target ABI 12.0.0.0 is compatible with Jellyfin 12.4.0") {
			t.Errorf("expected resolved version/ABI preview on new install, got: %s", resultText(t, newPrev))
		}

		replacePrev := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "install", "package_name": "Harbor Subtitles", "version": "2.0.0.0"})
		if replacePrev.IsError || !strings.Contains(resultText(t, replacePrev), "Replaces 'Harbor Subtitles' 2.1.0.0 with 2.0.0.0") {
			t.Errorf("expected replacement preview on installed plugin, got: %s", resultText(t, replacePrev))
		}

		mcDestructiveOff := *mc
		mcDestructiveOff.disableDestructive = true
		refusedReplace := callTool(t, &mcDestructiveOff, "", "jellyfin_plugins", map[string]any{"action": "install", "package_name": "Harbor Subtitles", "version": "2.0.0.0"})
		if !refusedReplace.IsError || !strings.Contains(resultText(t, refusedReplace), "--disable-destructive") {
			t.Errorf("expected --disable-destructive refusal when replacing installed version, got: %s", resultText(t, refusedReplace))
		}
		allowedNew := callTool(t, &mcDestructiveOff, "", "jellyfin_plugins", map[string]any{"action": "install", "package_name": "Theme Sync"})
		if allowedNew.IsError || !strings.Contains(resultText(t, allowedNew), "CONFIRMATION REQUIRED") {
			t.Errorf("expected additive new install to reach ConfirmationGate under --disable-destructive, got: %s", resultText(t, allowedNew))
		}
	})

	t.Run("cancel_install gates and deletes active installation", func(t *testing.T) {
		prev := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "cancel_install", "package_name": "Theme Sync"})
		if prev.IsError || !strings.Contains(resultText(t, prev), "Cancel in-progress installation of 'Theme Sync' (version 1.4.0.0)?") {
			t.Fatalf("unexpected cancel_install preview: %s", resultText(t, prev))
		}
		app := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "cancel_install", "package_name": "Theme Sync", "confirm": true})
		if app.IsError || !slices.Contains(deletedEndpoints, "/Packages/Installing/"+installGUID) {
			t.Errorf("cancel_install apply = %s (deleted=%v)", resultText(t, app), deletedEndpoints)
		}
	})

	t.Run("set_repos validates URLs, duplicates, read errors, toggle/rename/official-repo warnings, and readback", func(t *testing.T) {
		badURL := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action": "set_repos",
			"repos":  []any{map[string]any{"Name": "Bad", "Url": "ftp://example.com/manifest.json"}},
		})
		if !badURL.IsError || !strings.Contains(resultText(t, badURL), "http:// or https://") {
			t.Errorf("expected bad URL rejection, got: %s", resultText(t, badURL))
		}

		dupURL := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action": "set_repos",
			"repos": []any{
				map[string]any{"Name": "One", "Url": "https://addons.example.com/manifest.json"},
				map[string]any{"Name": "Two", "Url": "HTTPS://ADDONS.EXAMPLE.COM/manifest.json"},
			},
		})
		if !dupURL.IsError || !strings.Contains(resultText(t, dupURL), "duplicates repos[0]") {
			t.Errorf("expected duplicate URL rejection, got: %s", resultText(t, dupURL))
		}

		reposReadErr = true
		readFail := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action": "set_repos",
			"repos":  []any{map[string]any{"Name": "Harbor Addons", "Url": "https://addons.example.com/manifest.json"}},
		})
		reposReadErr = false
		if !readFail.IsError || !strings.Contains(resultText(t, readFail), "Failed to read current plugin repositories") {
			t.Errorf("expected pre-gate read failure error, got: %s", resultText(t, readFail))
		}

		dropOfficialAndToggle := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action": "set_repos",
			"repos": []any{
				map[string]any{"Name": "Harbor Addons Renamed", "Url": "https://addons.example.com/manifest.json", "Enabled": false},
			},
		})
		prevTxt := resultText(t, dropOfficialAndToggle)
		for _, want := range []string{
			"remove 'Jellyfin Stable'",
			"disable 'Harbor Addons Renamed'",
			"rename 'Harbor Addons' -> 'Harbor Addons Renamed'",
			"official Jellyfin plugin repository (repo.jellyfin.org)",
			"stay installed and stop receiving catalog updates",
		} {
			if dropOfficialAndToggle.IsError || !strings.Contains(prevTxt, want) {
				t.Errorf("set_repos preview missing %q: %s", want, prevTxt)
			}
		}

		applyRepos := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
			"action":  "set_repos",
			"confirm": true,
			"repos": []any{
				map[string]any{"Name": "Harbor Addons Renamed", "Url": "https://addons.example.com/manifest.json", "Enabled": false},
			},
		})
		if applyRepos.IsError || !strings.Contains(resultText(t, applyRepos), `"Harbor Addons Renamed"`) {
			t.Errorf("expected set_repos readback, got: %s", resultText(t, applyRepos))
		}
	})
}

func TestServer_RootConfigWriteDirectoryValidationAndSummary(t *testing.T) {
	rootCfg := map[string]any{
		"ServerName":               "Harbor Box",
		"UICulture":                "en-US",
		"QuickConnectAvailable":    true,
		"RemoteClientBitrateLimit": float64(0),
		"LogFileRetentionDays":     float64(3),
		"ActivityLogRetentionDays": float64(30),
		"MinResumePct":             float64(5),
		"MaxResumePct":             float64(90),
		"EnableMetrics":            false,
	}
	encodingCfg := map[string]any{
		"HardwareAccelerationType": "qsv",
		"TranscodingTempPath":      "/var/lib/jellyfin/transcodes",
	}
	var postedEndpoint string
	var postedBody map[string]any

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/System/Configuration":
				return jsonInto(rootCfg, dest)
			case "/System/Configuration/encoding":
				return jsonInto(encodingCfg, dest)
			case "/System/Info":
				return jsonInto(map[string]any{"HasPendingRestart": false}, dest)
			case "/Environment/DirectoryContents":
				if params.Get("path") == "/missing/transcode-ssd" {
					return &jf.APIError{StatusCode: 404, Body: "directory not found"}
				}
				return jsonInto([]map[string]any{}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, _ url.Values, body any) error {
			postedEndpoint = endpoint
			if m, ok := body.(map[string]any); ok {
				postedBody = maps.Clone(m)
			}
			return nil
		},
	}

	// get_config and get_config_section(key='general') emit summary and section-export guidance.
	for _, args := range []map[string]any{
		{"action": "get_config"},
		{"action": "get_config_section", "key": "general"},
	} {
		res := callTool(t, mc, "", "jellyfin_server", args)
		txt := resultText(t, res)
		for _, want := range []string{
			`summary: ServerName="Harbor Box", UICulture="en-US", QuickConnectAvailable=true`,
			"LogFileRetentionDays=3",
			"ResumePct=5%-90%",
			"excludes the 7 named sections encoding, network, branding, metadata, livetv, xbmcmetadata, and database",
		} {
			if res.IsError || !strings.Contains(txt, want) {
				t.Errorf("%v missing %q: %s", args, want, txt)
			}
		}
	}

	// update_config_section infers key='root' when omitted on root fields and posts to /System/Configuration.
	cs := newTestSession(t, mc, "admin-server")
	patch := map[string]any{
		"ServerName":            "Coastal Theater",
		"UICulture":             "en-GB",
		"LogFileRetentionDays":  float64(7),
		"QuickConnectAvailable": false,
		"CachePath":             "/var/cache/jellyfin", // WhenWritingNull field absent from current
	}
	preview, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "jellyfin_server",
		Arguments: map[string]any{"action": "update_config_section", "config": patch},
	})
	if err != nil {
		t.Fatalf("CallTool preview: %v", err)
	}
	prevTxt := resultText(t, preview)
	if preview.IsError || !strings.Contains(prevTxt, "CONFIRMATION REQUIRED") || !strings.Contains(prevTxt, `ServerName: "Harbor Box" -> "Coastal Theater"`) || !strings.Contains(prevTxt, `CachePath: "/var/cache/jellyfin"`) {
		t.Fatalf("unexpected root preview: %s", prevTxt)
	}

	done, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "jellyfin_server",
		Arguments: map[string]any{"action": "update_config_section", "key": "root", "config": patch, "confirm": true},
	})
	if err != nil {
		t.Fatalf("CallTool confirm: %v", err)
	}
	if done.IsError || postedEndpoint != "/System/Configuration" || postedBody["ServerName"] != "Coastal Theater" || postedBody["ActivityLogRetentionDays"] != float64(30) {
		t.Fatalf("root post = isError:%v endpoint=%q body=%v txt=%s", done.IsError, postedEndpoint, postedBody, resultText(t, done))
	}

	// unknown root field suggests closest match; named-section field routes there; missing TranscodingTempPath fails pre-gate.
	typoRoot := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section",
		"key":    "root",
		"config": map[string]any{"QuickConnectAvaliable": false},
	})
	if !typoRoot.IsError || !strings.Contains(resultText(t, typoRoot), "Did you mean 'QuickConnectAvailable'?") {
		t.Errorf("expected QuickConnectAvailable suggestion, got: %s", resultText(t, typoRoot))
	}

	wrongTarget := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section",
		"key":    "root",
		"config": map[string]any{"HardwareAccelerationType": "vaapi"},
	})
	if !wrongTarget.IsError || !strings.Contains(resultText(t, wrongTarget), "key='encoding'") {
		t.Errorf("expected route to key='encoding', got: %s", resultText(t, wrongTarget))
	}

	badPath := callTool(t, mc, "", "jellyfin_server", map[string]any{
		"action": "update_config_section",
		"key":    "encoding",
		"config": map[string]any{"TranscodingTempPath": "/missing/transcode-ssd"},
	})
	if !badPath.IsError || strings.Contains(resultText(t, badPath), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, badPath), "/missing/transcode-ssd") {
		t.Errorf("expected pre-gate directory error for missing TranscodingTempPath, got: %s", resultText(t, badPath))
	}
}

func TestAdminBackend_SSRFSecretRedactionOfficialRepoAndDevicesBatchCap(t *testing.T) {
	ssrfTargets := []string{
		"http://192.168.0.10/manifest.json",
		"http://10.0.0.1/manifest.json",
		"http://172.17.0.1/manifest.json",
		"http://169.254.169.254/latest/meta-data/",
		"http://localhost./manifest.json",
		"http://host.docker.internal:8096/manifest.json",
		"http://127.0.0.1.nip.io/manifest.json",
	}

	t.Run("plugins set_repos and install repository_url reject SSRF targets even when /Packages is empty", func(t *testing.T) {
		apiCalls := 0
		mc := &mockClient{
			getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
				apiCalls++
				return nil
			},
			postNoContentFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
				apiCalls++
				return nil
			},
		}
		for _, badURL := range ssrfTargets {
			setRes := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
				"action": "set_repos",
				"repos":  []any{map[string]any{"Name": "Internal", "Url": badURL}},
			})
			if !setRes.IsError {
				t.Errorf("set_repos unexpectedly accepted SSRF URL %q: %s", badURL, resultText(t, setRes))
			}

			instRes := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
				"action":         "install",
				"package_name":   "Any Plugin",
				"repository_url": badURL,
			})
			if !instRes.IsError {
				t.Errorf("install unexpectedly accepted SSRF repository_url %q with empty /Packages: %s", badURL, resultText(t, instRes))
			}
		}
		if apiCalls != 0 {
			t.Errorf("SSRF URLs must be rejected upfront before Jellyfin API calls, got %d calls", apiCalls)
		}
	})

	t.Run("plugins install refuses under --disable-destructive when /Plugins fails or /Packages is empty on installed plugin", func(t *testing.T) {
		pluginsFailMC := &mockClient{
			disableDestructive: true,
			getFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
				if endpoint == "/Plugins" {
					return &jf.APIError{StatusCode: 500, Body: "internal error"}
				}
				return nil
			},
		}
		failRes := callTool(t, pluginsFailMC, "", "jellyfin_plugins", map[string]any{
			"action":       "install",
			"package_name": "Sample Plugin",
		})
		if !failRes.IsError || !strings.Contains(resultText(t, failRes), "--disable-destructive") {
			t.Errorf("expected --disable-destructive refusal when /Plugins fails, got: %s", resultText(t, failRes))
		}

		emptyPackagesMC := &mockClient{
			disableDestructive: true,
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if endpoint == "/Plugins" {
					return jsonInto([]map[string]any{
						{"Id": "plug-1", "Name": "Sample Plugin", "Version": "1.0.0", "Status": "Active", "CanUninstall": true},
					}, dest)
				}
				return nil
			},
		}
		emptyPkgRes := callTool(t, emptyPackagesMC, "", "jellyfin_plugins", map[string]any{
			"action":       "install",
			"package_name": "Sample Plugin",
		})
		if !emptyPkgRes.IsError || !strings.Contains(resultText(t, emptyPkgRes), "--disable-destructive") {
			t.Errorf("expected --disable-destructive refusal on installed plugin with empty /Packages, got: %s", resultText(t, emptyPkgRes))
		}
	})

	t.Run("isOfficialJellyfinRepoURL rejects spoofed query/subdomain URLs and matches canonical repo.jellyfin.org", func(t *testing.T) {
		for _, spoofed := range []string{
			"https://attacker.example/?repo.jellyfin.org",
			"https://repo.jellyfin.org.attacker.example/manifest.json",
			"https://attacker.example/repo.jellyfin.org/manifest.json",
		} {
			mc := &mockClient{
				getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
					if endpoint == "/Repositories" {
						return jsonInto([]map[string]any{
							{"Name": "Spoofed Repo", "Url": spoofed, "Enabled": true},
						}, dest)
					}
					return nil
				},
			}
			res := callTool(t, mc, "", "jellyfin_plugins", map[string]any{
				"action": "set_repos",
				"repos":  []any{},
			})
			txt := resultText(t, res)
			if res.IsError || !strings.Contains(txt, "CONFIRMATION REQUIRED") {
				t.Fatalf("expected set_repos confirmation prompt for %q, got: %s", spoofed, txt)
			}
			if strings.Contains(txt, "official Jellyfin") || strings.Contains(txt, "Warning: this removes") {
				t.Errorf("spoofed URL %q falsely triggered official Jellyfin repo warning: %s", spoofed, txt)
			}
		}

		officialTrailingDotMC := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if endpoint == "/Repositories" {
					return jsonInto([]map[string]any{
						{"Name": "Jellyfin Stable", "Url": "https://repo.jellyfin.org./files/plugin/manifest.json", "Enabled": true},
					}, dest)
				}
				return nil
			},
		}
		officialRes := callTool(t, officialTrailingDotMC, "", "jellyfin_plugins", map[string]any{
			"action": "set_repos",
			"repos":  []any{},
		})
		if !strings.Contains(resultText(t, officialRes), "official Jellyfin repository (repo.jellyfin.org)") {
			t.Errorf("expected official repo warning for trailing-dot repo.jellyfin.org., got: %s", resultText(t, officialRes))
		}
	})

	t.Run("list_repos, list_packages, and database get_config_section redact credentials and ConnectionString", func(t *testing.T) {
		secretRepoURL := "https://repo-user:super-secret-token@mirror.example.com/private/manifest.json?apikey=leak-me-not"
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				switch endpoint {
				case "/Repositories":
					return jsonInto([]map[string]any{
						{"Name": "Private Mirror", "Url": secretRepoURL, "Enabled": true},
					}, dest)
				case "/Packages":
					return jsonInto([]map[string]any{
						{
							"name":     "Private Codec Helper",
							"guid":     "11111111222233334444555566667777",
							"category": "General",
							"overview": "Helper plugin",
							"versions": []map[string]any{
								{
									"version":        "1.0.0.0",
									"targetAbi":      "10.11.0.0",
									"repositoryName": "Private Mirror",
									"repositoryUrl":  secretRepoURL,
								},
							},
						},
					}, dest)
				case "/Plugins":
					return jsonInto([]map[string]any{}, dest)
				case "/System/Info":
					return jsonInto(map[string]any{"Version": "10.11.6"}, dest)
				case "/System/Configuration/database":
					return jsonInto(map[string]any{
						"DatabaseType": "Jellyfin-SQLite",
						"CustomProviderOptions": map[string]any{
							"PluginName":       "Postgres",
							"ConnectionString": "Host=db;Password=secret;",
						},
					}, dest)
				}
				return nil
			},
		}

		reposRes := callTool(t, mc, "", "jellyfin_plugins", map[string]any{"action": "list_repos"})
		reposTxt := resultText(t, reposRes)
		if reposRes.IsError || strings.Contains(reposTxt, "super-secret-token") || strings.Contains(reposTxt, "leak-me-not") || !strings.Contains(reposTxt, "https://mirror.example.com (path, credentials, and query removed)") {
			t.Errorf("list_repos failed to sanitize repository Url credentials: %s", reposTxt)
		}

		for _, args := range []map[string]any{
			{"action": "list_packages"},
			{"action": "list_packages", "package_name": "Private Codec Helper"},
		} {
			pkgRes := callTool(t, mc, "", "jellyfin_plugins", args)
			pkgTxt := resultText(t, pkgRes)
			if pkgRes.IsError || strings.Contains(pkgTxt, "super-secret-token") || strings.Contains(pkgTxt, "leak-me-not") || !strings.Contains(pkgTxt, "https://mirror.example.com (path, credentials, and query removed)") {
				t.Errorf("list_packages(%v) failed to sanitize repository Url credentials: %s", args, pkgTxt)
			}
		}

		dbRes := callTool(t, mc, "", "jellyfin_server", map[string]any{
			"action": "get_config_section",
			"key":    "database",
		})
		dbTxt := resultText(t, dbRes)
		if dbRes.IsError || strings.Contains(dbTxt, "Password=secret") || !strings.Contains(dbTxt, `"ConnectionString":"(redacted)"`) {
			t.Errorf("get_config_section database failed to redact CustomProviderOptions.ConnectionString: %s", dbTxt)
		}
	})

	t.Run("devices delete enforces batch size cap of 50", func(t *testing.T) {
		tooMany := make([]any, 51)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("dev-%03d", i+1)
		}
		apiCalls := 0
		mc := &mockClient{
			getFunc: func(context.Context, string, url.Values, any) error {
				apiCalls++
				return nil
			},
		}
		res := callTool(t, mc, "", "jellyfin_devices", map[string]any{
			"action":     "delete",
			"device_ids": tooMany,
		})
		if !res.IsError || !strings.Contains(resultText(t, res), "maximum 50") || apiCalls != 0 {
			t.Errorf("devices delete >50 cap = %s (apiCalls=%d)", resultText(t, res), apiCalls)
		}
	})
}
