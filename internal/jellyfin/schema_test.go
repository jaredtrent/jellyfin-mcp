package jellyfin

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestCleanSchema_StripsOptionalNullUnionsAndKeepsRequiredSlicesNullable(t *testing.T) {
	inSchema := SchemaFor[BrowseInput]()
	b, err := json.Marshal(inSchema)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"null"`) {
		t.Errorf("BrowseInput schema still contains null union: %s", b)
	}

	outSchema := SchemaFor[ItemListOutput]()
	resolved, err := outSchema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	// Zero-value ItemListOutput (substituted by go-sdk on error results) must validate cleanly.
	var zeroMap any
	zb, _ := json.Marshal(ItemListOutput{})
	_ = json.Unmarshal(zb, &zeroMap)
	if err := resolved.Validate(zeroMap); err != nil {
		t.Errorf("zero ItemListOutput failed validation: %v", err)
	}
	// Non-empty ItemListOutput must also validate cleanly.
	next := 50
	full := ItemListOutput{
		TotalCount:     100,
		Shown:          1,
		NextStartIndex: &next,
		Items:          []MediaItem{{ID: "1", Name: "Film", Type: "Movie", Year: 2024}},
		Notes:          []string{"more available"},
	}
	var fullMap any
	fb, _ := json.Marshal(full)
	_ = json.Unmarshal(fb, &fullMap)
	if err := resolved.Validate(fullMap); err != nil {
		t.Errorf("populated ItemListOutput failed validation: %v", err)
	}
}

func TestWithEnumsFiltered_PrunesPropertiesAndRequired(t *testing.T) {
	s := WithEnumsFiltered[UserDataInput](map[string][]any{
		"action": {"get_user_data"},
	}, []string{"action", "item_id"})
	if len(s.Properties) != 2 {
		t.Errorf("properties = %v, want only action and item_id", s.Properties)
	}
	if _, hasConfirm := s.Properties["confirm"]; hasConfirm {
		t.Error("confirm property should be pruned in read-only schema")
	}
}

func TestAllInputAndOutputSchemasCompileWithoutOptionalNulls(t *testing.T) {
	inputs := []*jsonschema.Schema{
		SchemaFor[NoInput](),
		SchemaFor[LibrariesInput](),
		SchemaFor[SearchInput](),
		SchemaFor[BrowseInput](),
		SchemaFor[GetItemInput](),
		SchemaFor[RecommendationsInput](),
		SchemaFor[TVShowsInput](),
		SchemaFor[MusicInput](),
		SchemaFor[UserDataInput](),
		SchemaFor[PlaylistsInput](),
		SchemaFor[CollectionsInput](),
		SchemaFor[SessionsInput](),
		SchemaFor[PlaybackInput](),
		SchemaFor[SystemInfoInput](),
		SchemaFor[UsersInput](),
		SchemaFor[LibraryManageInput](),
		SchemaFor[PluginsInput](),
		SchemaFor[LiveTVInput](),
		SchemaFor[MetadataInput](),
		SchemaFor[SubtitlesLyricsInput](),
		SchemaFor[ImagesInput](),
		SchemaFor[DevicesInput](),
		SchemaFor[ServerManageInput](),
		SchemaFor[ItemExtrasInput](),
		SchemaFor[AnalyticsInput](),
		SchemaFor[PlaybackStatsInput](),
	}
	for i, s := range inputs {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("input[%d]: %v", i, err)
		}
		if strings.Contains(string(b), `"null"`) {
			t.Errorf("input[%d] still contains null union: %s", i, b)
		}
		for propName, prop := range s.Properties {
			if prop.Type == "" {
				t.Errorf("input[%d] property %q has empty schema type", i, propName)
			}
			if prop.Type == "array" && (prop.Items == nil || prop.Items.Type == "") {
				t.Errorf("input[%d] array property %q lacks typed items", i, propName)
			}
		}
	}

	_ = SchemaFor[LibraryListOutput]()
	_ = SchemaFor[ItemListOutput]()
	detailOutSchema := SchemaFor[DetailedItemOutput]()
	detailResolved, err := detailOutSchema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var zeroDetail any
	zdb, _ := json.Marshal(DetailedItemOutput{})
	_ = json.Unmarshal(zdb, &zeroDetail)
	if err := detailResolved.Validate(zeroDetail); err != nil {
		t.Errorf("zero DetailedItemOutput failed validation: %v", err)
	}
	playOutSchema := SchemaFor[PlaybackCommandOutput]()
	playResolved, err := playOutSchema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var zeroPlay any
	zpb, _ := json.Marshal(PlaybackCommandOutput{})
	_ = json.Unmarshal(zpb, &zeroPlay)
	if err := playResolved.Validate(zeroPlay); err != nil {
		t.Errorf("zero PlaybackCommandOutput failed validation: %v", err)
	}
	_ = SchemaFor[RecommendationsOutput]()
	_ = SchemaFor[TVShowsOutput]()
	_ = SchemaFor[SessionsOutput]()
	analyticsOutSchema := SchemaFor[AnalyticsOutput]()
	analyticsResolved, err := analyticsOutSchema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var zeroAnalytics any
	zab, _ := json.Marshal(AnalyticsOutput{})
	_ = json.Unmarshal(zab, &zeroAnalytics)
	if err := analyticsResolved.Validate(zeroAnalytics); err != nil {
		t.Errorf("zero AnalyticsOutput failed validation: %v", err)
	}
	statsOutSchema := SchemaFor[PlaybackStatsOutput]()
	statsResolved, err := statsOutSchema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var zeroStats any
	zb, _ := json.Marshal(PlaybackStatsOutput{})
	_ = json.Unmarshal(zb, &zeroStats)
	if err := statsResolved.Validate(zeroStats); err != nil {
		t.Errorf("zero PlaybackStatsOutput failed validation: %v", err)
	}
	sysOutSchema := SchemaFor[SystemInfoOutput]()
	sysResolved, err := sysOutSchema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var zeroSys any
	zsb, _ := json.Marshal(SystemInfoOutput{})
	_ = json.Unmarshal(zsb, &zeroSys)
	if err := sysResolved.Validate(zeroSys); err != nil {
		t.Errorf("zero SystemInfoOutput failed validation: %v", err)
	}
}

func TestFreeformJSONInputSchemas_EnforceObjectAndObjectArrayTypes(t *testing.T) {
	cases := []struct {
		name   string
		schema *jsonschema.Schema
		valid  []map[string]any
		bad    []map[string]any
	}{
		{
			name:   "ServerManageInput",
			schema: SchemaFor[ServerManageInput](),
			valid: []map[string]any{
				{"action": "update_config_section", "key": "branding", "config": map[string]any{"LoginDisclaimer": "Notice"}},
				{"action": "set_task_triggers", "task_id": "t1", "triggers": []any{}},
				{"action": "set_task_triggers", "task_id": "t1", "triggers": []any{map[string]any{"Type": "DailyTrigger", "TimeOfDayTicks": float64(0)}}},
			},
			bad: []map[string]any{
				{"action": "update_config_section", "key": "branding", "config": `{"LoginDisclaimer":"Notice"}`},
				{"action": "update_config_section", "key": "branding", "config": []any{"LoginDisclaimer"}},
				{"action": "set_task_triggers", "task_id": "t1", "triggers": `[{"Type":"DailyTrigger"}]`},
				{"action": "set_task_triggers", "task_id": "t1", "triggers": []any{"DailyTrigger"}},
			},
		},
		{
			name:   "UsersInput",
			schema: SchemaFor[UsersInput](),
			valid: []map[string]any{
				{"action": "update_config", "user_id": "u1", "config": map[string]any{"AudioLanguagePreference": "eng"}},
			},
			bad: []map[string]any{
				{"action": "update_config", "user_id": "u1", "config": `{"AudioLanguagePreference":"eng"}`},
			},
		},
		{
			name:   "LibraryManageInput",
			schema: SchemaFor[LibraryManageInput](),
			valid: []map[string]any{
				{"action": "update_options", "folder_name": "Movies", "library_options": map[string]any{"EnableRealtimeMonitor": true}},
			},
			bad: []map[string]any{
				{"action": "update_options", "folder_name": "Movies", "library_options": `{"EnableRealtimeMonitor":true}`},
			},
		},
		{
			name:   "PluginsInput",
			schema: SchemaFor[PluginsInput](),
			valid: []map[string]any{
				{"action": "update_config", "plugin_id": "p1", "config": map[string]any{"AutoSkip": true}},
				{"action": "set_repos", "repos": []any{map[string]any{"Name": "Example", "Url": "https://example.invalid/manifest.json", "Enabled": true}}},
			},
			bad: []map[string]any{
				{"action": "update_config", "plugin_id": "p1", "config": `{"AutoSkip":true}`},
				{"action": "set_repos", "repos": `[{"Name":"Example"}]`},
				{"action": "set_repos", "repos": []any{"https://example.invalid/manifest.json"}},
			},
		},
	}

	for _, tc := range cases {
		resolved, err := tc.schema.Resolve(nil)
		if err != nil {
			t.Fatalf("%s Resolve: %v", tc.name, err)
		}
		for _, v := range tc.valid {
			if err := resolved.Validate(v); err != nil {
				t.Errorf("%s rejected valid input %v: %v", tc.name, v, err)
			}
		}
		for _, b := range tc.bad {
			if err := resolved.Validate(b); err == nil {
				t.Errorf("%s accepted invalid input %v", tc.name, b)
			}
		}
	}
}
