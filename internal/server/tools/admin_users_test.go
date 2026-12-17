package tools_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

const testAdminTargetUserID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"

// postCall records one PostNoContent request.
type postCall struct {
	endpoint string
	params   url.Values
	body     any
}

// recordingUsersClient returns a mock that records every PostNoContent call
// and fails the test if a request is sent with any other write verb.
func recordingUsersClient(t *testing.T, calls *[]postCall) *mockClient {
	t.Helper()
	return &mockClient{
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			*calls = append(*calls, postCall{endpoint: endpoint, params: params, body: body})
			return nil
		},
		postFunc: func(_ context.Context, endpoint string, _ url.Values, _ any, _ any) error {
			t.Errorf("unexpected Post to %s", endpoint)
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			t.Errorf("unexpected Del to %s", endpoint)
			return nil
		},
	}
}

func assertSinglePost(t *testing.T, calls []postCall, wantEndpoint, wantUserID string) postCall {
	t.Helper()
	if len(calls) != 1 {
		t.Fatalf("expected 1 POST, got %d: %+v", len(calls), calls)
	}
	c := calls[0]
	if c.endpoint != wantEndpoint {
		t.Errorf("endpoint = %q, want %q", c.endpoint, wantEndpoint)
	}
	if got := c.params.Get("userId"); got != wantUserID {
		t.Errorf("userId query = %q, want %q (params: %v)", got, wantUserID, c.params)
	}
	return c
}

func TestUsers_UpdatePassword_UsesQueryUserID(t *testing.T) {
	var calls []postCall
	mc := recordingUsersClient(t, &calls)

	result := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":   "update_password",
		"confirm":  true,
		"user_id":  testAdminTargetUserID,
		"password": "placeholder-password",
	})

	if text := resultText(t, result); result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	c := assertSinglePost(t, calls, "/Users/Password", testAdminTargetUserID)
	body, ok := c.body.(map[string]any)
	if !ok || body["NewPw"] != "placeholder-password" {
		t.Errorf("body = %#v, want NewPw set", c.body)
	}
}

func TestUsers_UpdateConfig_RawConfigAsksConfirmation(t *testing.T) {
	var calls []postCall
	mc := recordingUsersClient(t, &calls)
	mc.getFunc = func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{
			"Name": "User A",
			"Configuration": map[string]any{
				"AudioLanguagePreference": "fra",
				"PlayDefaultAudioTrack":   true,
			},
		}, dest)
	}
	result := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "update_config", "user_id": "user-1", "config": map[string]any{"AudioLanguagePreference": "eng"}})
	text := resultText(t, result)
	for _, want := range []string{"CONFIRMATION REQUIRED", "Update configuration for user 'User A'?", "AudioLanguagePreference: \"fra\" -> \"eng\"", "Other user preferences stay unchanged."} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	if len(calls) != 0 {
		t.Errorf("POST sent without confirmation: %v", calls)
	}
}

func TestUsers_UpdateConfig_RawConfigUsesQueryUserID(t *testing.T) {
	var calls []postCall
	mc := recordingUsersClient(t, &calls)
	// Raw config patches are merged onto the user's current Configuration so
	// unspecified preferences are preserved.
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		if !strings.HasPrefix(endpoint, "/Users/") {
			t.Errorf("unexpected GET %s", endpoint)
		}
		if m, ok := dest.(*map[string]any); ok {
			*m = map[string]any{"Name": "Placeholder", "Configuration": map[string]any{"AudioLanguagePreference": "fra"}}
		}
		return nil
	}

	result := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":  "update_config",
		"confirm": true,
		"user_id": testAdminTargetUserID,
		"config":  map[string]any{"SubtitleLanguagePreference": "eng"},
	})

	if text := resultText(t, result); result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	c := assertSinglePost(t, calls, "/Users/Configuration", testAdminTargetUserID)
	body, ok := c.body.(map[string]any)
	if !ok || body["SubtitleLanguagePreference"] != "eng" || body["AudioLanguagePreference"] != "fra" {
		t.Errorf("body = %#v, want merged configuration preserving AudioLanguagePreference", c.body)
	}
}

func TestUsers_UpdateConfig_MergeUsesQueryUserID(t *testing.T) {
	var calls []postCall
	var getEndpoint string
	mc := recordingUsersClient(t, &calls)
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		getEndpoint = endpoint
		return jsonInto(map[string]any{
			"Name": "User A",
			"Configuration": map[string]any{
				"AudioLanguagePreference": "jpn",
			},
		}, dest)
	}

	result := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":            "update_config",
		"user_id":           testAdminTargetUserID,
		"subtitle_language": "eng",
	})

	if text := resultText(t, result); result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if want := "/Users/" + testAdminTargetUserID; getEndpoint != want {
		t.Errorf("GET endpoint = %q, want %q", getEndpoint, want)
	}
	c := assertSinglePost(t, calls, "/Users/Configuration", testAdminTargetUserID)
	body, ok := c.body.(map[string]any)
	if !ok {
		t.Fatalf("body = %#v, want a configuration map", c.body)
	}
	if body["SubtitleLanguagePreference"] != "eng" || body["AudioLanguagePreference"] != "jpn" {
		t.Errorf("body = %#v, want the fetched configuration merged with the new subtitle language", body)
	}
}

func TestUsers_UpdatePolicy_KeepsPathUserID(t *testing.T) {
	var calls []postCall
	mc := recordingUsersClient(t, &calls)
	mc.getFunc = func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Name": "User A", "Policy": map[string]any{}}, dest)
	}

	result := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":   "update_policy",
		"confirm":  true,
		"user_id":  testAdminTargetUserID,
		"is_admin": false,
	})

	if text := resultText(t, result); result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 POST, got %d", len(calls))
	}
	if want := "/Users/" + testAdminTargetUserID + "/Policy"; calls[0].endpoint != want {
		t.Errorf("endpoint = %q, want %q", calls[0].endpoint, want)
	}
	if len(calls[0].params) != 0 {
		t.Errorf("expected no query parameters, got %v", calls[0].params)
	}
}

func TestUsers_UpdatePassword_WarnsDevicesMustSignInAgain(t *testing.T) {
	var calls []postCall
	mc := recordingUsersClient(t, &calls)
	mc.getFunc = func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Name": "User A"}, dest)
	}

	res := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":   "update_password",
		"user_id":  testAdminTargetUserID,
		"password": "new-password",
	})
	text := resultText(t, res)
	for _, want := range []string{"CONFIRMATION REQUIRED", "Change the password for user 'User A'?", "signed-in devices must sign in again"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	if len(calls) != 0 {
		t.Errorf("expected no POST before confirmation, got %d", len(calls))
	}
}

func TestUsers_UpdatePolicy_FolderRestrictionSetsEnableAllFoldersFalseAndResolvesNames(t *testing.T) {
	var calls []postCall
	mc := recordingUsersClient(t, &calls)
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/Library/VirtualFolders":
			return jsonInto([]map[string]any{
				{"Name": "Movies", "ItemId": "folder-movies"},
				{"Name": "TV Shows", "ItemId": "folder-tv"},
			}, dest)
		default:
			return jsonInto(map[string]any{
				"Name":   "User B",
				"Policy": map[string]any{"EnableAllFolders": true},
			}, dest)
		}
	}

	contradictory := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":             "update_policy",
		"user_id":            testAdminTargetUserID,
		"enable_all_folders": true,
		"enabled_folder_ids": []any{"folder-movies"},
	})
	if !contradictory.IsError || !strings.Contains(resultText(t, contradictory), "enable_all_folders=true cannot be combined with enabled_folder_ids") {
		t.Errorf("expected contradictory policy error, got: %s", resultText(t, contradictory))
	}

	promptRes := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":             "update_policy",
		"user_id":            testAdminTargetUserID,
		"is_admin":           false,
		"enabled_folder_ids": []any{"folder-movies"},
	})
	promptText := resultText(t, promptRes)
	for _, want := range []string{"CONFIRMATION REQUIRED", "Update permissions for user 'User B'?", "remove administrator access", "restrict library access to 'Movies'"} {
		if !strings.Contains(promptText, want) {
			t.Errorf("missing %q in %s", want, promptText)
		}
	}

	applyRes := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":             "update_policy",
		"user_id":            testAdminTargetUserID,
		"enabled_folder_ids": []any{"folder-movies"},
		"confirm":            true,
	})
	if applyRes.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, applyRes))
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 POST, got %d", len(calls))
	}
	policy, ok := calls[0].body.(map[string]any)
	if !ok {
		t.Fatalf("body = %#v, want policy map", calls[0].body)
	}
	if policy["EnableAllFolders"] != false {
		t.Errorf("EnableAllFolders = %v, want false when enabled_folder_ids is provided", policy["EnableAllFolders"])
	}
}

func TestUsers_QuickConnectAuthorize_NamesTargetUserAndPassesUserID(t *testing.T) {
	var calls []postCall
	mc := recordingUsersClient(t, &calls)
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		if endpoint == "/Users/"+testAdminTargetUserID {
			return jsonInto(map[string]any{"Name": "Kids Profile"}, dest)
		}
		return jsonInto(map[string]any{"Name": "Default Admin"}, dest)
	}

	emptyCode := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "qc_authorize"})
	if !emptyCode.IsError || !strings.Contains(resultText(t, emptyCode), "displayed on the device") {
		t.Errorf("expected device-code prompt error, got: %s", resultText(t, emptyCode))
	}

	unconfirmed := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":  "qc_authorize",
		"code":    "482910",
		"user_id": testAdminTargetUserID,
	})
	text := resultText(t, unconfirmed)
	for _, want := range []string{"CONFIRMATION REQUIRED", "Authorize Quick Connect code '482910' for user 'Kids Profile'?"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("POST sent before confirmation: %v", calls)
	}

	confirmed := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":  "qc_authorize",
		"code":    "482910",
		"user_id": testAdminTargetUserID,
		"confirm": true,
	})
	if confirmed.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, confirmed))
	}
	c := assertSinglePost(t, calls, "/QuickConnect/Authorize", testAdminTargetUserID)
	if got := c.params.Get("code"); got != "482910" {
		t.Errorf("code = %q, want 482910", got)
	}
}

func TestUsers_RejectsUnknownAndPolicyFieldsInConfig(t *testing.T) {
	var calls []postCall
	mc := recordingUsersClient(t, &calls)
	mc.getFunc = func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{
			"Name":          "User A",
			"Configuration": map[string]any{"SubtitleMode": "Default", "PlayDefaultAudioTrack": true},
			"Policy":        map[string]any{"EnableContentDownloading": true, "IsAdministrator": false},
		}, dest)
	}

	policyInConfig := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action": "update_config", "user_id": testAdminTargetUserID, "config": map[string]any{"EnableContentDownloading": false}, "confirm": true,
	})
	if txt := resultText(t, policyInConfig); !policyInConfig.IsError || !strings.Contains(txt, "UserPolicy") || !strings.Contains(txt, "action='update_policy'") || !strings.Contains(txt, "EnableContentDownloading") {
		t.Errorf("policy field in update_config = %s", txt)
	}

	supportedPolicy := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action": "update_config", "user_id": testAdminTargetUserID, "config": map[string]any{"IsAdministrator": true}, "confirm": true,
	})
	if txt := resultText(t, supportedPolicy); !supportedPolicy.IsError || !strings.Contains(txt, "action='update_policy' with is_admin") {
		t.Errorf("supported policy field in update_config = %s", txt)
	}

	configOnUpdatePolicy := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action": "update_policy", "user_id": testAdminTargetUserID, "is_admin": false, "config": map[string]any{"EnableContentDownloading": false}, "confirm": true,
	})
	if txt := resultText(t, configOnUpdatePolicy); !configOnUpdatePolicy.IsError || !strings.Contains(txt, "update_policy doesn't accept config") || !strings.Contains(txt, "policy={'EnableContentDownloading'") {
		t.Errorf("config passed to update_policy = %s", txt)
	}

	typoPref := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action": "update_config", "user_id": testAdminTargetUserID, "config": map[string]any{"SubtitleLangugePreference": "eng"}, "confirm": true,
	})
	if txt := resultText(t, typoPref); !typoPref.IsError || !strings.Contains(txt, "Did you mean 'SubtitleLanguagePreference'?") {
		t.Errorf("typo in update_config = %s", txt)
	}

	if len(calls) != 0 {
		t.Errorf("calls = %d, want 0 for rejected config patches", len(calls))
	}
}

func TestUsers_PolicyStrictFolderIDsLostLibrariesAndLockoutWarnings(t *testing.T) {
	const (
		moviesID = "11111111111111111111111111111111"
		showsID  = "22222222222222222222222222222222"
		musicID  = "33333333333333333333333333333333"
		bogusID  = "000000000000000000000000deadbeef"
	)
	var posts []postCall
	mc := recordingUsersClient(t, &posts)
	mc.getUserIDFunc = func(context.Context) (string, error) { return testAdminTargetUserID, nil }
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/Library/VirtualFolders":
			return jsonInto([]map[string]any{
				{"Name": "Movies", "ItemId": moviesID},
				{"Name": "TV Shows", "ItemId": showsID},
				{"Name": "Music", "ItemId": musicID},
			}, dest)
		case "/Users":
			return jsonInto([]map[string]any{
				{"Id": testAdminTargetUserID, "Name": "SoloAdmin", "Policy": map[string]any{"IsAdministrator": true, "IsDisabled": false, "EnableAllFolders": true}},
			}, dest)
		default:
			return jsonInto(map[string]any{
				"Id":     testAdminTargetUserID,
				"Name":   "SoloAdmin",
				"Policy": map[string]any{"IsAdministrator": true, "IsDisabled": false, "EnableAllFolders": true},
			}, dest)
		}
	}

	// Unknown 32-hex folder GUID must fail pre-gate with available libraries listed.
	badFolder := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":             "update_policy",
		"user_id":            testAdminTargetUserID,
		"enabled_folder_ids": []any{bogusID},
	})
	badText := resultText(t, badFolder)
	if !badFolder.IsError || strings.Contains(badText, "CONFIRMATION REQUIRED") || !strings.Contains(badText, "No library matches '"+bogusID+"'") || !strings.Contains(badText, "'Movies'") {
		t.Fatalf("expected pre-gate error for unknown folder GUID, got: %s", badText)
	}

	// No-op policy update returns without confirmation prompt or POST.
	noop := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":             "update_policy",
		"user_id":            testAdminTargetUserID,
		"is_admin":           true,
		"enable_all_folders": true,
	})
	if noop.IsError || !strings.Contains(resultText(t, noop), "already has those permissions; nothing changed") || len(posts) != 0 {
		t.Errorf("expected no-op policy result, got: %s (posts=%d)", resultText(t, noop), len(posts))
	}

	// Valid folder restriction + removing admin warns about lost libraries, connected account, and last active admin.
	preview := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":             "update_policy",
		"user_id":            testAdminTargetUserID,
		"is_admin":           false,
		"enabled_folder_ids": []any{"Movies"},
	})
	prevText := resultText(t, preview)
	for _, want := range []string{
		"CONFIRMATION REQUIRED",
		"restrict library access to 'Movies' (loses access to 'TV Shows', 'Music')",
		"Warning: this is the connected account",
		"last active administrator",
	} {
		if !strings.Contains(prevText, want) {
			t.Errorf("missing %q in preview: %s", want, prevText)
		}
	}
}

func TestUsers_CultureNormalizationTypedDisableDestructiveAndQuickConnectRedaction(t *testing.T) {
	var posts []postCall
	mc := recordingUsersClient(t, &posts)
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/Localization/Cultures":
			return jsonInto([]map[string]any{
				{"Name": "English", "DisplayName": "English", "TwoLetterISOLanguageName": "en", "ThreeLetterISOLanguageName": "eng"},
				{"Name": "Spanish; Castilian", "DisplayName": "Spanish; Castilian", "TwoLetterISOLanguageName": "es", "ThreeLetterISOLanguageName": "spa"},
			}, dest)
		case "/QuickConnect/Enabled":
			return jsonInto(false, dest)
		default:
			return jsonInto(map[string]any{
				"Id":            testAdminTargetUserID,
				"Name":          "Reader",
				"Configuration": map[string]any{"SubtitleLanguagePreference": "", "AudioLanguagePreference": ""},
			}, dest)
		}
	}

	// Language name and 2-letter ISO code normalize to 3-letter ISO 639-2 and echo changes.
	res := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":            "update_config",
		"user_id":           testAdminTargetUserID,
		"subtitle_language": "English",
		"audio_language":    "es",
	})
	txt := resultText(t, res)
	if res.IsError || !strings.Contains(txt, `SubtitleLanguagePreference: "" -> "eng"`) || !strings.Contains(txt, `AudioLanguagePreference: "" -> "spa"`) {
		t.Fatalf("expected normalized language echo, got: %s", txt)
	}
	c := assertSinglePost(t, posts, "/Users/Configuration", testAdminTargetUserID)
	body := c.body.(map[string]any)
	if body["SubtitleLanguagePreference"] != "eng" || body["AudioLanguagePreference"] != "spa" {
		t.Errorf("stored config = %v", body)
	}

	// Unknown language fails before POST.
	posts = nil
	badLang := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":            "update_config",
		"user_id":           testAdminTargetUserID,
		"subtitle_language": "Klingon",
	})
	if !badLang.IsError || len(posts) != 0 {
		t.Errorf("expected unknown language error with 0 posts, got: %s (posts=%d)", resultText(t, badLang), len(posts))
	}

	// Top-level parameter passed inside config points to subtitle_language.
	wrongPlace := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":  "update_config",
		"user_id": testAdminTargetUserID,
		"config":  map[string]any{"subtitle_language": "eng"},
	})
	if !wrongPlace.IsError || !strings.Contains(resultText(t, wrongPlace), "Pass subtitle_language directly on update_config") {
		t.Errorf("expected top-level subtitle_language hint, got: %s", resultText(t, wrongPlace))
	}

	// Under --disable-destructive, typed update_config is refused too.
	mc.disableDestructive = true
	refused := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action":            "update_config",
		"user_id":           testAdminTargetUserID,
		"subtitle_language": "English",
	})
	if !refused.IsError || !strings.Contains(resultText(t, refused), "--disable-destructive") {
		t.Errorf("expected --disable-destructive refusal on typed update_config, got: %s", resultText(t, refused))
	}
	mc.disableDestructive = false

	// qc_initiate withholds Secret and DeviceId; 401 when Quick Connect is off reports Quick Connect disabled.
	mc.postFunc = func(_ context.Context, endpoint string, _ url.Values, _ any, dest any) error {
		if endpoint != "/QuickConnect/Initiate" {
			t.Fatalf("unexpected POST %s", endpoint)
		}
		return jsonInto(map[string]any{
			"Secret":        "super-secret-token-value",
			"Code":          "482913",
			"DeviceId":      "dev-secret",
			"Authenticated": false,
			"DateAdded":     "2026-10-01T12:00:00Z",
		}, dest)
	}
	qcInit := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "qc_initiate"})
	qcText := resultText(t, qcInit)
	if qcInit.IsError || strings.Contains(qcText, "super-secret-token-value") || strings.Contains(qcText, "dev-secret") || !strings.Contains(qcText, "482913") || !strings.Contains(qcText, "qc_authorize") {
		t.Errorf("qc_initiate leaked secret or omitted code/hint: %s", qcText)
	}

	mc.postFunc = func(_ context.Context, _ string, _ url.Values, _ any, _ any) error {
		return &jf.APIError{StatusCode: http.StatusUnauthorized, Body: "Quick connect is disabled"}
	}
	qcOff := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "qc_initiate"})
	if !qcOff.IsError || !strings.Contains(resultText(t, qcOff), "Quick Connect is disabled") {
		t.Errorf("expected Quick Connect disabled error on 401, got: %s", resultText(t, qcOff))
	}

	// qc_authorize rejects malformed non-6-digit code before confirmation gate.
	cs := newTestSession(t, mc, "")
	badCode, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "jellyfin_users",
		Arguments: map[string]any{"action": "qc_authorize", "code": "482 913"},
	})
	if err != nil || !badCode.IsError || strings.Contains(resultText(t, badCode), "CONFIRMATION REQUIRED") {
		t.Errorf("expected pre-gate 6-digit code error, got err=%v text=%s", err, resultText(t, badCode))
	}

	// Passing username to get points directly to user_id instead of list.
	misrouted := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "get", "username": "viewer"})
	if !misrouted.IsError || !strings.Contains(resultText(t, misrouted), `pass user_id="viewer"`) {
		t.Errorf("expected username->user_id hint, got: %s", resultText(t, misrouted))
	}
}

func TestUsers_RenameResetPasswordPolicyObjectAndGuards(t *testing.T) {
	var posts []postCall
	mc := recordingUsersClient(t, &posts)
	mc.getUserIDFunc = func(context.Context) (string, error) { return "99999999999999999999999999999999", nil }
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/Users":
			return jsonInto([]map[string]any{
				{
					"Id":   "99999999999999999999999999999999",
					"Name": "admin",
					"Policy": map[string]any{
						"IsAdministrator": true,
						"IsDisabled":      false,
					},
				},
				{
					"Id":   testAdminTargetUserID,
					"Name": "viewer",
					"Policy": map[string]any{
						"IsAdministrator":          false,
						"IsDisabled":               false,
						"EnableAllFolders":         true,
						"EnableContentDownloading": true,
						"EnableRemoteAccess":       true,
						"MaxActiveSessions":        float64(0),
					},
					"Configuration": map[string]any{"SubtitleMode": "Default"},
				},
			}, dest)
		case "/Users/99999999999999999999999999999999":
			return jsonInto(map[string]any{"Id": "99999999999999999999999999999999", "Name": "admin"}, dest)
		case "/Users/" + testAdminTargetUserID:
			return jsonInto(map[string]any{
				"Id":   testAdminTargetUserID,
				"Name": "viewer",
				"Policy": map[string]any{
					"IsAdministrator":          false,
					"IsDisabled":               false,
					"EnableAllFolders":         true,
					"EnableContentDownloading": true,
					"EnableRemoteAccess":       true,
					"MaxActiveSessions":        float64(0),
				},
				"Configuration": map[string]any{"SubtitleMode": "Default"},
			}, dest)
		case "/Library/VirtualFolders":
			return jsonInto([]map[string]any{
				{"Name": "Movies", "ItemId": "11111111111111111111111111111111"},
				{"Name": "Shows", "ItemId": "22222222222222222222222222222222"},
			}, dest)
		default:
			return &jf.APIError{StatusCode: http.StatusNotFound, Body: "not found"}
		}
	}

	// missing user_id names the connected acting account.
	missUID := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "update_config", "subtitle_language": "eng"})
	if !missUID.IsError || !strings.Contains(resultText(t, missUID), "connected account is 'admin'") {
		t.Errorf("expected acting user in missing user_id error, got: %s", resultText(t, missUID))
	}

	// stray cross-action params are rejected.
	for _, bad := range []map[string]any{
		{"action": "list", "code": "123456"},
		{"action": "get", "user_id": "viewer", "password": "secret"},
		{"action": "create", "username": "guest", "is_admin": true},
		{"action": "qc_status", "new_name": "other"},
	} {
		res := callTool(t, mc, "", "jellyfin_users", bad)
		if !res.IsError || !strings.Contains(resultText(t, res), "not supported for action") {
			t.Errorf("expected stray param error for %v, got: %s", bad, resultText(t, res))
		}
	}

	// get with EnableAllFolders=true populates enabled_folder_names with all server libraries.
	getRes := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "get", "user_id": "viewer"})
	if getRes.IsError || !strings.Contains(resultText(t, getRes), `"enabled_folder_names":`) || !strings.Contains(resultText(t, getRes), `"Movies"`) {
		t.Errorf("expected all library names on get when EnableAllFolders=true, got: %s", resultText(t, getRes))
	}

	// rename rejects collision with existing user pre-gate, gates valid rename, and posts full UserDto to /Users?userId=.
	dupRename := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "rename", "user_id": "viewer", "new_name": "ADMIN"})
	if !dupRename.IsError || strings.Contains(resultText(t, dupRename), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, dupRename), "already uses that name") {
		t.Errorf("expected duplicate rename rejection pre-gate, got: %s", resultText(t, dupRename))
	}
	renameGate := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "rename", "user_id": "viewer", "new_name": "viewer_renamed"})
	if renameGate.IsError || !strings.Contains(resultText(t, renameGate), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, renameGate), "Rename user 'viewer' to 'viewer_renamed'?") {
		t.Fatalf("expected rename confirmation preview, got: %s", resultText(t, renameGate))
	}
	renameApply := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "rename", "user_id": "viewer", "new_name": "viewer_renamed", "confirm": true})
	if renameApply.IsError {
		t.Fatalf("rename apply failed: %s", resultText(t, renameApply))
	}
	rc := assertSinglePost(t, posts, "/Users", testAdminTargetUserID)
	rBody := rc.body.(map[string]any)
	if rBody["Name"] != "viewer_renamed" || rBody["Id"] != testAdminTargetUserID || rBody["Policy"] == nil {
		t.Errorf("unexpected rename body: %#v", rBody)
	}
	posts = nil

	// reset_password=true rejects password combo, gates with no-password warning, and sends ResetPassword=true; current_password sends CurrentPw.
	badReset := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "update_password", "user_id": "viewer", "reset_password": true, "password": "abc"})
	if !badReset.IsError {
		t.Errorf("expected reset_password + password rejection, got: %s", resultText(t, badReset))
	}
	resetGate := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "update_password", "user_id": "viewer", "reset_password": true})
	if resetGate.IsError || !strings.Contains(resultText(t, resetGate), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, resetGate), "no password") {
		t.Fatalf("expected reset_password confirmation warning, got: %s", resultText(t, resetGate))
	}
	resetApply := callTool(t, mc, "", "jellyfin_users", map[string]any{"action": "update_password", "user_id": "viewer", "reset_password": true, "confirm": true})
	if resetApply.IsError {
		t.Fatalf("reset_password apply failed: %s", resultText(t, resetApply))
	}
	pwc := assertSinglePost(t, posts, "/Users/Password", testAdminTargetUserID)
	if pwc.body.(map[string]any)["ResetPassword"] != true {
		t.Errorf("expected ResetPassword=true, got: %#v", pwc.body)
	}
	posts = nil

	curPwApply := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action": "update_password", "user_id": "viewer", "password": "new-password", "current_password": "old-password", "confirm": true,
	})
	if curPwApply.IsError {
		t.Fatalf("current_password apply failed: %s", resultText(t, curPwApply))
	}
	cpw := assertSinglePost(t, posts, "/Users/Password", testAdminTargetUserID)
	if cpw.body.(map[string]any)["CurrentPw"] != "old-password" || cpw.body.(map[string]any)["NewPw"] != "new-password" {
		t.Errorf("expected CurrentPw and NewPw, got: %#v", cpw.body)
	}
	posts = nil

	// update_policy policy object rejects unknown keys, previews diff, and merges onto existing UserPolicy.
	badPolicyKey := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action": "update_policy", "user_id": "viewer", "policy": map[string]any{"EnableContntDownloading": false},
	})
	if !badPolicyKey.IsError || !strings.Contains(resultText(t, badPolicyKey), "EnableContentDownloading") {
		t.Errorf("expected typo suggestion on policy object, got: %s", resultText(t, badPolicyKey))
	}
	polGate := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action": "update_policy", "user_id": "viewer",
		"policy": map[string]any{"EnableContentDownloading": false, "EnableRemoteAccess": false, "MaxParentalRating": 7, "MaxActiveSessions": 2},
	})
	if polGate.IsError || !strings.Contains(resultText(t, polGate), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, polGate), "EnableContentDownloading: true -> false") {
		t.Fatalf("expected policy diff preview, got: %s", resultText(t, polGate))
	}
	polApply := callTool(t, mc, "", "jellyfin_users", map[string]any{
		"action": "update_policy", "user_id": "viewer", "confirm": true,
		"policy": map[string]any{"EnableContentDownloading": false, "EnableRemoteAccess": false, "MaxParentalRating": 7, "MaxActiveSessions": 2},
	})
	if polApply.IsError || len(posts) != 1 {
		t.Fatalf("policy apply failed: %s (posts=%d)", resultText(t, polApply), len(posts))
	}
	pBody := posts[0].body.(map[string]any)
	if pBody["EnableContentDownloading"] != false || pBody["EnableRemoteAccess"] != false || pBody["EnableAllFolders"] != true {
		t.Errorf("merged policy lost existing fields or new patch: %#v", pBody)
	}
	posts = nil

	// missing Policy or Configuration on fetched user refuses to overwrite with defaults.
	emptyMC := recordingUsersClient(t, &posts)
	emptyMC.getFunc = func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{"Id": testAdminTargetUserID, "Name": "PartialUser"}, dest)
	}
	noPol := callTool(t, emptyMC, "", "jellyfin_users", map[string]any{"action": "update_policy", "user_id": testAdminTargetUserID, "is_disabled": true, "confirm": true})
	if !noPol.IsError || len(posts) != 0 {
		t.Errorf("expected missing Policy guard error, got: %s", resultText(t, noPol))
	}
	noCfg := callTool(t, emptyMC, "", "jellyfin_users", map[string]any{"action": "update_config", "user_id": testAdminTargetUserID, "subtitle_language": "eng"})
	if !noCfg.IsError || len(posts) != 0 {
		t.Errorf("expected missing Configuration guard error, got: %s", resultText(t, noCfg))
	}

	// RO projection on monitor-server rejects write actions and advertises admin-server in its description.
	roSession := newTestSession(t, mc, "monitor-server")
	toolsList, err := roSession.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools monitor-server: %v", err)
	}
	foundRODesc := false
	for _, tl := range toolsList.Tools {
		if tl.Name == "jellyfin_users" {
			foundRODesc = strings.Contains(tl.Description, "admin-server")
		}
	}
	if !foundRODesc {
		t.Errorf("expected monitor-server jellyfin_users description to mention admin-server")
	}
	if roRes, roErr := roSession.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "jellyfin_users",
		Arguments: map[string]any{"action": "rename", "user_id": "viewer", "new_name": "other"},
	}); roErr == nil && (roRes == nil || !roRes.IsError) {
		t.Errorf("expected monitor-server RO schema to reject write action rename, got: %s", resultText(t, roRes))
	}
}
