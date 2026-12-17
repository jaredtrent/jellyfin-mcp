package jellyfin

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// BaseItemDto has no FileName property, so the get_item output schema must not
// declare a file_name field that could only ever be empty.
func TestDetailedItemOutput_DeclaresNoFileName(t *testing.T) {
	typ := reflect.TypeOf(DetailedItemOutput{})
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "file_name" {
			t.Errorf("DetailedItemOutput.%s declares %q", typ.Field(i).Name, name)
		}
	}
}

// marshalJSON is v as JSON, failing the test when it cannot be encoded.
func marshalJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshaling %T: %v", v, err)
	}
	return string(b)
}

// Counts and lists are present even when zero or empty, and an output that
// serves several actions shows only the fields of the action that filled it.
func TestOutputs_AlwaysPresentFields(t *testing.T) {
	tests := []struct {
		name    string
		value   any
		present []string
		absent  []string
	}{
		{
			name:    "item list counts",
			value:   ItemListOutput{},
			present: []string{`"total_count":0`, `"shown":0`},
		},
		{
			name:    "item list with no items",
			value:   ItemListOutput{Items: []MediaItem{}},
			present: []string{`"items":[]`},
		},
		{
			name:    "media item without group_by_series counts",
			value:   MediaItem{ID: "m1", Name: "Movie", Type: "Movie"},
			present: []string{`"id":"m1"`, `"name":"Movie"`, `"type":"Movie"`},
			absent:  []string{`"matching_episodes"`, `"total_episodes"`, `"resolution"`},
		},
		{
			name:    "series item from group_by_series",
			value:   MediaItem{ID: "s1", Name: "Show", Type: "Series", MatchingEpisodes: 3, TotalEpisodes: 10},
			present: []string{`"matching_episodes":3`, `"total_episodes":10`},
			absent:  []string{`"resolution"`},
		},
		{
			name:    "sessions list with no sessions",
			value:   SessionsOutput{Sessions: &[]SessionInfo{}},
			present: []string{`"sessions":[]`},
			absent:  []string{`"resume"`},
		},
		{
			name:    "library stats with no types",
			value:   AnalyticsOutput{Stats: &[]TypeCount{}},
			present: []string{`"stats":[]`},
			absent: []string{
				`"unread_types"`, `"total_size_gb"`, `"total_size_mb"`, `"total_runtime_hours"`, `"by_type"`,
				`"size_report_type"`, `"size_report"`, `"codec_report"`, `"items"`,
				`"total_count"`, `"total_is_lower_bound"`, `"shown"`, `"days"`, `"window_start"`,
				`"undated_count"`, `"total_groups"`, `"duplicates"`, `"merged_versions"`, `"notes"`,
			},
		},
		{
			name:    "playback stats history with no entries",
			value:   PlaybackStatsOutput{History: &[]PlaybackHistoryEntry{}},
			present: []string{`"history":[]`},
			absent:  []string{`"item_summary"`, `"users"`, `"most_played"`, `"unwatched"`, `"total_count"`, `"shown"`, `"notes"`},
		},
		{
			name:    "playback stats most_played with zero plays",
			value:   PopularItemEntry{ID: "m1", Name: "Movie", Type: "Movie"},
			present: []string{`"users_played":0`, `"total_plays":0`},
			absent:  []string{`"year"`, `"series_name"`, `"last_played"`},
		},
		{
			name:    "played status of a user who never played",
			value:   PlayedStatusUser{},
			present: []string{`"played":false`},
		},
		{
			name:    "season with no episodes",
			value:   SeasonInfo{},
			present: []string{`"episode_count":0`},
		},
		{
			name:    "duplicates with an unknown year",
			value:   DuplicateGroup{},
			present: []string{`"year":0`},
		},
		{
			name:    "play state that is not paused",
			value:   PlayStateInfo{},
			present: []string{`"is_paused":false`},
			absent:  []string{`"play_method"`},
		},
		{
			name:    "transcoding info that re-encodes both streams",
			value:   TranscodingInfo{},
			present: []string{`"is_video_direct":false`, `"is_audio_direct":false`},
			absent:  []string{`"video_codec"`, `"audio_codec"`, `"container"`, `"bitrate_kbps"`, `"transcode_reasons"`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := marshalJSON(t, tc.value)
			for _, want := range tc.present {
				if !strings.Contains(got, want) {
					t.Errorf("%s lacks %s", got, want)
				}
			}
			for _, unwanted := range tc.absent {
				if strings.Contains(got, unwanted) {
					t.Errorf("%s has %s", got, unwanted)
				}
			}
		})
	}
}

// --- ToStringSlice (sanity check; extensive tests are in helpers_test.go) ---

func TestToStringSlice_Sanity(t *testing.T) {
	// []string pass-through
	got := ToStringSlice([]string{"a", "b"})
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("[]string: got %v", got)
	}

	// []any with strings
	got = ToStringSlice([]any{"x", "y", "z"})
	if !reflect.DeepEqual(got, []string{"x", "y", "z"}) {
		t.Errorf("[]any: got %v", got)
	}

	// nil
	got = ToStringSlice(nil)
	if got != nil {
		t.Errorf("nil: expected nil, got %v", got)
	}

	// Unsupported type
	got = ToStringSlice(42)
	if got != nil {
		t.Errorf("int: expected nil, got %v", got)
	}

	// []any with no strings yields nil
	got = ToStringSlice([]any{1, 2, 3})
	if got != nil {
		t.Errorf("[]any no strings: expected nil, got %v", got)
	}
}
