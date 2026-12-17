package jellyfin

import (
	"reflect"
	"strings"
	"testing"
)

func TestValidateServerSectionPatch_AcceptsNullableAndCaseInsensitiveKeys(t *testing.T) {
	// GET /System/Configuration/branding omits LoginDisclaimer when unset.
	current := map[string]any{"SplashscreenEnabled": false}
	patch := map[string]any{"logindisclaimer": "Authorized users only"}

	got, err := ValidateServerSectionPatch("branding", current, patch)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]any{"LoginDisclaimer": "Authorized users only"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("canonical patch = %v, want %v", got, want)
	}
}

func TestValidateServerSectionPatch_RejectsUnknownWrongSectionAndTypeMismatch(t *testing.T) {
	encodingCurrent := map[string]any{"EnableThrottling": false, "H264Crf": float64(23)}

	tests := []struct {
		name    string
		section string
		current map[string]any
		patch   map[string]any
		wantSub []string
	}{
		{
			name:    "typo in encoding suggests real field",
			section: "encoding",
			current: encodingCurrent,
			patch:   map[string]any{"EnableThrotteling": true},
			wantSub: []string{"Unknown field 'EnableThrotteling'", "Did you mean 'EnableThrottling'?", "Valid fields for 'encoding':"},
		},
		{
			name:    "snake_case in branding suggests PascalCase",
			section: "branding",
			current: map[string]any{"SplashscreenEnabled": false},
			patch:   map[string]any{"login_disclaimer": "Maintenance tonight"},
			wantSub: []string{"Unknown field 'login_disclaimer'", "Did you mean 'LoginDisclaimer'?", "SplashscreenEnabled"},
		},
		{
			name:    "field from another named section routes there",
			section: "encoding",
			current: encodingCurrent,
			patch:   map[string]any{"EnableRemoteAccess": true},
			wantSub: []string{"belongs to config section 'network', not 'encoding'", "key='network'"},
		},
		{
			name:    "root ServerConfiguration field routes to key='root'",
			section: "network",
			current: map[string]any{"EnableHttps": false},
			patch:   map[string]any{"QuickConnectAvailable": true},
			wantSub: []string{"general server setting (shown by get_config)", "key='root'", "QuickConnectAvailable"},
		},
		{
			name:    "boolean field rejects string value",
			section: "encoding",
			current: encodingCurrent,
			patch:   map[string]any{"EnableThrottling": "yes"},
			wantSub: []string{"Field 'EnableThrottling'", "expects a boolean (true or false)", `got string ("yes")`},
		},
		{
			name:    "integer field rejects fractional float and null",
			section: "encoding",
			current: encodingCurrent,
			patch:   map[string]any{"H264Crf": 20.5},
			wantSub: []string{"Field 'H264Crf'", "expects an integer", "got number (20.5)"},
		},
		{
			name:    "non-nullable boolean rejects null",
			section: "encoding",
			current: encodingCurrent,
			patch:   map[string]any{"EnableThrottling": nil},
			wantSub: []string{"Field 'EnableThrottling'", "expects a boolean (true or false)", "got null"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateServerSectionPatch(tc.section, tc.current, tc.patch)
			if err == nil {
				t.Fatalf("expected error for %v, got nil", tc.patch)
			}
			msg := err.Error()
			for _, sub := range tc.wantSub {
				if !strings.Contains(msg, sub) {
					t.Errorf("error %q lacks %q", msg, sub)
				}
			}
		})
	}
}

func TestValidateUserConfigPatch_DistinguishesPreferencesAndPolicy(t *testing.T) {
	// AudioLanguagePreference can be absent from current when unset in Jellyfin.
	current := map[string]any{"SubtitleLanguagePreference": "", "PlayDefaultAudioTrack": true}

	got, err := ValidateUserConfigPatch(current, map[string]any{"audiolanguagepreference": "jpn"})
	if err != nil {
		t.Fatalf("unexpected error for nullable UserConfiguration field: %v", err)
	}
	if got["AudioLanguagePreference"] != "jpn" {
		t.Errorf("got %v, want AudioLanguagePreference='jpn'", got)
	}

	_, err = ValidateUserConfigPatch(current, map[string]any{"IsAdministrator": true})
	if err == nil || !strings.Contains(err.Error(), "action='update_policy' with is_admin") {
		t.Errorf("supported policy field error = %v", err)
	}

	_, err = ValidateUserConfigPatch(current, map[string]any{"EnableContentDownloading": false})
	if err == nil || !strings.Contains(err.Error(), "UserPolicy") || !strings.Contains(err.Error(), "policy={'EnableContentDownloading'") {
		t.Errorf("policy field in update_config error = %v", err)
	}

	_, err = ValidateUserConfigPatch(current, map[string]any{"SubtitleLangugePreference": "eng"})
	if err == nil || !strings.Contains(err.Error(), "Did you mean 'SubtitleLanguagePreference'?") {
		t.Errorf("typo UserConfiguration error = %v", err)
	}

	polCurrent := map[string]any{"EnableContentDownloading": true, "EnableRemoteAccess": true}
	polGot, err := ValidateUserPolicyPatch(polCurrent, map[string]any{"enablecontentdownloading": false, "MaxParentalRating": 7})
	if err != nil || polGot["EnableContentDownloading"] != false || polGot["MaxParentalRating"] != 7 {
		t.Errorf("ValidateUserPolicyPatch = %v, err=%v", polGot, err)
	}
	if _, err := ValidateUserPolicyPatch(polCurrent, map[string]any{"SubtitleMode": "Always"}); err == nil || !strings.Contains(err.Error(), "action='update_config'") {
		t.Errorf("expected preference key rejection in ValidateUserPolicyPatch, got: %v", err)
	}
}

func TestValidateLibraryOptionsAndPluginPatch(t *testing.T) {
	libCurrent := map[string]any{"EnableRealtimeMonitor": false}
	if _, err := ValidateLibraryOptionsPatch("Movies", libCurrent, map[string]any{"EnableRealTimeMonitoring": true}); err == nil || !strings.Contains(err.Error(), "Did you mean 'EnableRealtimeMonitor'?") || strings.Contains(err.Error(), "Valid fields") {
		t.Errorf("expected concise EnableRealtimeMonitor suggestion without 42-field dump, got: %v", err)
	}
	if _, err := ValidateLibraryOptionsPatch("Movies", libCurrent, map[string]any{"PathInfos": []any{map[string]any{"Path": "/mnt/movies"}}}); err == nil || !strings.Contains(err.Error(), "action=add_path") || !strings.Contains(err.Error(), "action=remove_path") {
		t.Errorf("expected PathInfos rejection routing to add_path/remove_path, got: %v", err)
	}
	// PreferredMetadataLanguage is omitted by Jellyfin when null, yet valid.
	if got, err := ValidateLibraryOptionsPatch("Movies", libCurrent, map[string]any{"PreferredMetadataLanguage": "de"}); err != nil || got["PreferredMetadataLanguage"] != "de" {
		t.Errorf("expected PreferredMetadataLanguage to succeed, got %v, err=%v", got, err)
	}

	pluginCurrent := map[string]any{"AutoSkip": false, "MaxSeconds": float64(90)}
	if _, err := ValidatePluginConfigPatch("Sample Plugin", pluginCurrent, map[string]any{"AutoSkp": true}); err == nil || !strings.Contains(err.Error(), "Did you mean 'AutoSkip'?") {
		t.Errorf("expected AutoSkip suggestion, got: %v", err)
	}
	if _, err := ValidatePluginConfigPatch("Sample Plugin", pluginCurrent, map[string]any{"MaxSeconds": "ninety"}); err == nil || !strings.Contains(err.Error(), "expects a number") {
		t.Errorf("expected type error on MaxSeconds, got: %v", err)
	}
}

func TestMergeDiffFormatConfigChangesAndRedactSecrets(t *testing.T) {
	base := map[string]any{
		"HardwareDecodingCodecs": []any{"h264", "vc1"},
		"H264Crf":                float64(23),
		"H265Crf":                float64(28),
		"EnableThrottling":       false,
		"EnableTonemapping":      false,
		"EnableHardwareEncoding": false,
		"EncodingThreadCount":    float64(-1),
		"MaxMuxingQueueSize":     float64(2048),
		"CertificatePassword":    "",
		"RepositoryUrl":          "https://user:secret@example.com/repo/manifest.json?token=abc",
		"Nested":                 map[string]any{"Keep": "same", "Flag": false},
	}
	patch := map[string]any{
		"hardwaredecodingcodecs": []any{"h264", "hevc", "mpeg2video", "vp9", "av1"},
		"H264Crf":                float64(20),
		"H265Crf":                float64(26),
		"EnableThrottling":       true,
		"EnableTonemapping":      true,
		"EnableHardwareEncoding": true,
		"EncodingThreadCount":    float64(4),
		"MaxMuxingQueueSize":     float64(4096),
		"CertificatePassword":    "new-pass",
		"RepositoryUrl":          "https://user2:secret2@example.com/v2/manifest.json?token=def",
		"Nested":                 map[string]any{"Flag": true},
	}
	merged := MergeConfig(base, patch)
	if nested, _ := merged["Nested"].(map[string]any); nested["Keep"] != "same" || nested["Flag"] != true {
		t.Fatalf("expected recursive nested merge, got: %v", merged["Nested"])
	}
	changes := DiffConfig(base, merged)
	if len(changes) != 11 {
		t.Fatalf("len(changes) = %d, want 11: %v", len(changes), changes)
	}
	rendered := FormatConfigChanges(changes)
	if strings.Contains(rendered, "and ") && strings.Contains(rendered, "more") {
		t.Errorf("expected all 11 changes shown without truncation, got: %s", rendered)
	}
	for _, want := range []string{
		`HardwareDecodingCodecs: ["h264", "vc1"] -> ["h264", "hevc", "mpeg2video", "vp9", "av1"] (replaces whole list; added: "hevc", "mpeg2video", "vp9", "av1"; removed: "vc1")`,
		`CertificatePassword: "" -> (hidden)`,
		`Nested.Flag: false -> true`,
		`https://example.com/…`,
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered diff missing %q:\n%s", want, rendered)
		}
	}
	for _, secret := range []string{"new-pass", "secret2", "token=def"} {
		if strings.Contains(rendered, secret) {
			t.Errorf("rendered diff leaked %q:\n%s", secret, rendered)
		}
	}

	sec, roots := ClassifyServerPatchFields(map[string]any{
		"ServerName":               "Theater",
		"UICulture":                "en-GB",
		"EncodingThreadCount":      float64(4),
		"HardwareAccelerationType": "qsv",
	})
	if sec != "encoding" || !reflect.DeepEqual(roots, []string{"ServerName", "UICulture"}) {
		t.Errorf("ClassifyServerPatchFields = (%q, %v), want (\"encoding\", [ServerName UICulture])", sec, roots)
	}
	if !IsRootConfigAliasKey("server") || !IsRootConfigAliasKey("general") || IsRootConfigAliasKey("encoding") {
		t.Errorf("unexpected IsRootConfigAliasKey results")
	}
}

func TestRedactSecretsAndConfigDiff_ConnectionStringMaskingAndTypedNilContainers(t *testing.T) {
	baseSection := map[string]any{
		"DatabaseType": "Jellyfin-SQLite",
		"CustomProviderOptions": map[string]any{
			"PluginName":        "Postgres",
			"ConnectionString":  "Host=db.internal;Port=5432;Username=jf;Password=super-secret-db-pass;",
			"connection_string": "Server=replica;Pwd=another-secret;",
		},
	}
	redacted := MergeConfig(baseSection, nil)
	RedactSecrets(redacted)
	opts := redacted["CustomProviderOptions"].(map[string]any)
	if opts["ConnectionString"] != RedactedValue {
		t.Errorf("CustomProviderOptions.ConnectionString = %v, want %q", opts["ConnectionString"], RedactedValue)
	}
	if opts["connection_string"] != RedactedValue {
		t.Errorf("CustomProviderOptions.connection_string = %v, want %q", opts["connection_string"], RedactedValue)
	}
	if opts["PluginName"] != "Postgres" {
		t.Errorf("CustomProviderOptions.PluginName = %v, want Postgres", opts["PluginName"])
	}

	next := MergeConfig(baseSection, map[string]any{
		"CustomProviderOptions": map[string]any{
			"ConnectionString": "Host=db2.internal;Password=rotated-secret;",
		},
	})
	diff := FormatConfigChanges(DiffConfig(baseSection, next))
	if strings.Contains(diff, "super-secret-db-pass") || strings.Contains(diff, "rotated-secret") {
		t.Errorf("FormatConfigChanges leaked database ConnectionString secret: %s", diff)
	}
	if !strings.Contains(diff, "CustomProviderOptions.ConnectionString: (hidden) -> (hidden)") {
		t.Errorf("FormatConfigChanges = %q, want hidden ConnectionString diff", diff)
	}

	var nilMap map[string]any
	if m, ok := AsConfigMap(nilMap); ok || m != nil {
		t.Errorf("AsConfigMap(typed nil map) = (%v, %v), want (nil, false)", m, ok)
	}
	var nilMapSlice []map[string]any
	if s, ok := AsSlice(nilMapSlice); ok || s != nil {
		t.Errorf("AsSlice(typed nil []map[string]any) = (%v, %v), want (nil, false)", s, ok)
	}
}
