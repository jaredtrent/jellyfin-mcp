package jellyfin

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestMediaItemFrom(t *testing.T) {
	tests := []struct {
		name   string
		input  map[string]any
		expect map[string]any
	}{
		{
			name:   "nil input returns an item with empty identity fields",
			input:  nil,
			expect: map[string]any{"id": "", "name": "", "type": ""},
		},
		{
			name: "minimal item with only Id, Name, Type",
			input: map[string]any{
				"Id":   "abc123",
				"Name": "Test Movie",
				"Type": "Movie",
			},
			expect: map[string]any{
				"id":   "abc123",
				"name": "Test Movie",
				"type": "Movie",
			},
		},
		{
			name: "full item with all fields populated",
			input: map[string]any{
				"Id":                "movie-001",
				"Name":              "Lucid Horizon",
				"Type":              "Movie",
				"ProductionYear":    float64(2011),
				"Overview":          "A cartographer maps a city that rearranges itself every night.",
				"CommunityRating":   float64(7.3),
				"OfficialRating":    "PG-13",
				"RunTimeTicks":      float64(72600000000), // 121 minutes
				"SeriesName":        "MyShow",
				"IndexNumber":       float64(3),
				"ParentIndexNumber": float64(2),
				"UserData": map[string]any{
					"Played":           true,
					"PlayedPercentage": float64(85.0),
					"IsFavorite":       true,
				},
			},
			expect: map[string]any{
				"id":                  "movie-001",
				"name":                "Lucid Horizon",
				"type":                "Movie",
				"year":                2011,
				"overview":            "A cartographer maps a city that rearranges itself every night.",
				"community_rating":    float64(7.3),
				"official_rating":     "PG-13",
				"runtime_minutes":     int64(72600000000) / TicksPerMinute,
				"played":              true,
				"progress":            "85%",
				"favorite":            true,
				"series_name":         "MyShow",
				"index_number":        3,
				"parent_index_number": 2,
			},
		},
		{
			name: "missing optional fields do not appear in output",
			input: map[string]any{
				"Id":   "x",
				"Name": "X",
				"Type": "Series",
			},
			expect: map[string]any{
				"id":   "x",
				"name": "X",
				"type": "Series",
			},
		},
		{
			name: "overview truncated to OverviewMaxLen",
			input: map[string]any{
				"Id":       "trunc",
				"Name":     "Long Overview",
				"Type":     "Movie",
				"Overview": strings.Repeat("a", 300),
			},
			expect: map[string]any{
				"id":       "trunc",
				"name":     "Long Overview",
				"type":     "Movie",
				"overview": strings.Repeat("a", OverviewMaxLen),
			},
		},
		{
			name: "overview exactly at max length is not truncated",
			input: map[string]any{
				"Id":       "exact",
				"Name":     "Exact Len",
				"Type":     "Movie",
				"Overview": strings.Repeat("b", OverviewMaxLen),
			},
			expect: map[string]any{
				"id":       "exact",
				"name":     "Exact Len",
				"type":     "Movie",
				"overview": strings.Repeat("b", OverviewMaxLen),
			},
		},
		{
			name: "runtime computed from RunTimeTicks divided by TicksPerMinute",
			input: map[string]any{
				"Id":           "rt",
				"Name":         "Runtime Test",
				"Type":         "Movie",
				"RunTimeTicks": float64(5 * int64(TicksPerMinute)), // 5 minutes
			},
			expect: map[string]any{
				"id":              "rt",
				"name":            "Runtime Test",
				"type":            "Movie",
				"runtime_minutes": int64(5),
			},
		},
		{
			name: "zero RunTimeTicks omitted",
			input: map[string]any{
				"Id":           "rt0",
				"Name":         "Zero Runtime",
				"Type":         "Movie",
				"RunTimeTicks": float64(0),
			},
			expect: map[string]any{
				"id":   "rt0",
				"name": "Zero Runtime",
				"type": "Movie",
			},
		},
		{
			name: "UserData with Played only",
			input: map[string]any{
				"Id":   "ud1",
				"Name": "Played Only",
				"Type": "Movie",
				"UserData": map[string]any{
					"Played":     true,
					"IsFavorite": false,
				},
			},
			expect: map[string]any{
				"id":     "ud1",
				"name":   "Played Only",
				"type":   "Movie",
				"played": true,
			},
		},
		{
			name: "UserData with IsFavorite only",
			input: map[string]any{
				"Id":   "ud2",
				"Name": "Fav Only",
				"Type": "Movie",
				"UserData": map[string]any{
					"Played":     false,
					"IsFavorite": true,
				},
			},
			expect: map[string]any{
				"id":       "ud2",
				"name":     "Fav Only",
				"type":     "Movie",
				"favorite": true,
			},
		},
		{
			name: "UserData with PlayedPercentage zero omitted",
			input: map[string]any{
				"Id":   "ud3",
				"Name": "No Progress",
				"Type": "Movie",
				"UserData": map[string]any{
					"PlayedPercentage": float64(0),
				},
			},
			expect: map[string]any{
				"id":   "ud3",
				"name": "No Progress",
				"type": "Movie",
			},
		},
		{
			name: "series context fields",
			input: map[string]any{
				"Id":                "ep1",
				"Name":              "First Light",
				"Type":              "Episode",
				"SeriesName":        "Harbor Lights",
				"IndexNumber":       float64(1),
				"ParentIndexNumber": float64(1),
			},
			expect: map[string]any{
				"id":                  "ep1",
				"name":                "First Light",
				"type":                "Episode",
				"series_name":         "Harbor Lights",
				"episode_code":        "S01E01",
				"index_number":        1,
				"parent_index_number": 1,
			},
		},
		{
			name: "specials episode preserves zero index_number and parent_index_number",
			input: map[string]any{
				"Id":                "ep0",
				"Name":              "Behind the Curtain",
				"Type":              "Episode",
				"SeriesName":        "Harbor Lights",
				"IndexNumber":       float64(0),
				"ParentIndexNumber": float64(0),
			},
			expect: map[string]any{
				"id":                  "ep0",
				"name":                "Behind the Curtain",
				"type":                "Episode",
				"series_name":         "Harbor Lights",
				"episode_code":        "S00E00",
				"index_number":        0,
				"parent_index_number": 0,
			},
		},
		{
			name: "specials season preserves zero index_number",
			input: map[string]any{
				"Id":          "s0",
				"Name":        "Specials",
				"Type":        "Season",
				"IndexNumber": float64(0),
			},
			expect: map[string]any{
				"id":           "s0",
				"name":         "Specials",
				"type":         "Season",
				"index_number": 0,
			},
		},
		{
			name: "episode with null IndexNumber omits episode_code instead of S01E00",
			input: map[string]any{
				"Id":                "ep-null",
				"Name":              "Chapter 1",
				"Type":              "Episode",
				"SeriesName":        "Signal Fires",
				"IndexNumber":       nil,
				"ParentIndexNumber": float64(1),
			},
			expect: map[string]any{
				"id":                  "ep-null",
				"name":                "Chapter 1",
				"type":                "Episode",
				"series_name":         "Signal Fires",
				"parent_index_number": 1,
			},
		},
		{
			name: "zero CommunityRating omitted",
			input: map[string]any{
				"Id":              "cr0",
				"Name":            "No Rating",
				"Type":            "Movie",
				"CommunityRating": float64(0),
			},
			expect: map[string]any{
				"id":   "cr0",
				"name": "No Rating",
				"type": "Movie",
			},
		},
		{
			name: "empty overview omitted",
			input: map[string]any{
				"Id":       "ov0",
				"Name":     "No Overview",
				"Type":     "Movie",
				"Overview": "",
			},
			expect: map[string]any{
				"id":   "ov0",
				"name": "No Overview",
				"type": "Movie",
			},
		},
		{
			name: "empty OfficialRating omitted",
			input: map[string]any{
				"Id":             "or0",
				"Name":           "No Official Rating",
				"Type":           "Movie",
				"OfficialRating": "",
			},
			expect: map[string]any{
				"id":   "or0",
				"name": "No Official Rating",
				"type": "Movie",
			},
		},
		{
			name: "video resolution formatted as width x height",
			input: map[string]any{
				"Id":        "vid1",
				"Name":      "Cropped Scope",
				"Type":      "Movie",
				"MediaType": "Video",
				"Width":     float64(1920),
				"Height":    float64(800),
			},
			expect: map[string]any{
				"id":         "vid1",
				"name":       "Cropped Scope",
				"type":       "Movie",
				"resolution": "1920x800",
			},
		},
		{
			name: "zero or partial dimensions omit resolution",
			input: map[string]any{
				"Id":     "vid0",
				"Name":   "Unmeasured Video",
				"Type":   "Movie",
				"Width":  float64(1920),
				"Height": float64(0),
			},
			expect: map[string]any{
				"id":   "vid0",
				"name": "Unmeasured Video",
				"type": "Movie",
			},
		},
		{
			name: "photo dimensions do not set video resolution",
			input: map[string]any{
				"Id":        "ph1",
				"Name":      "Holiday Photo",
				"Type":      "Photo",
				"MediaType": "Photo",
				"Width":     float64(4032),
				"Height":    float64(3024),
			},
			expect: map[string]any{
				"id":   "ph1",
				"name": "Holiday Photo",
				"type": "Photo",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertJSONEqual(t, MediaItemFrom(tc.input), tc.expect)
		})
	}
}

func TestDetailedItemFrom(t *testing.T) {
	tests := []struct {
		name   string
		input  map[string]any
		expect map[string]any
	}{
		{
			name: "overview is NOT truncated in detailed view",
			input: map[string]any{
				"Id":       "det1",
				"Name":     "Full Overview",
				"Type":     "Movie",
				"Overview": strings.Repeat("x", 500),
			},
			expect: map[string]any{
				"id":       "det1",
				"name":     "Full Overview",
				"type":     "Movie",
				"overview": strings.Repeat("x", 500),
			},
		},
		{
			name: "dates truncated to DateOnlyLen",
			input: map[string]any{
				"Id":           "det2",
				"Name":         "Dated Item",
				"Type":         "Series",
				"PremiereDate": "2020-05-15T00:00:00.0000000Z",
				"EndDate":      "2023-12-31T23:59:59.0000000Z",
			},
			expect: map[string]any{
				"id":            "det2",
				"name":          "Dated Item",
				"type":          "Series",
				"premiere_date": "2020-05-15",
				"end_date":      "2023-12-31",
			},
		},
		{
			name: "CriticRating included",
			input: map[string]any{
				"Id":           "det3",
				"Name":         "Critic Rated",
				"Type":         "Movie",
				"CriticRating": float64(92),
			},
			expect: map[string]any{
				"id":            "det3",
				"name":          "Critic Rated",
				"type":          "Movie",
				"critic_rating": float64(92),
			},
		},
		{
			name: "zero CriticRating omitted",
			input: map[string]any{
				"Id":           "det3b",
				"Name":         "No Critic",
				"Type":         "Movie",
				"CriticRating": float64(0),
			},
			expect: map[string]any{
				"id":   "det3b",
				"name": "No Critic",
				"type": "Movie",
			},
		},
		{
			name: "taglines, genres, artists extracted via ToStringSlice",
			input: map[string]any{
				"Id":       "det4",
				"Name":     "Sliced",
				"Type":     "Movie",
				"Taglines": []any{"Nothing stays where you left it"},
				"Genres":   []any{"Action", "Sci-Fi"},
				"Artists":  []any{"Elara Voss"},
			},
			expect: map[string]any{
				"id":       "det4",
				"name":     "Sliced",
				"type":     "Movie",
				"taglines": []string{"Nothing stays where you left it"},
				"genres":   []string{"Action", "Sci-Fi"},
				"artists":  []string{"Elara Voss"},
			},
		},
		{
			name: "studios extracted from objects with Name field",
			input: map[string]any{
				"Id":   "det5",
				"Name": "Studio Test",
				"Type": "Movie",
				"Studios": []any{
					map[string]any{"Name": "Ridgeline Studios"},
					map[string]any{"Name": "Emberlight Films"},
				},
			},
			expect: map[string]any{
				"id":      "det5",
				"name":    "Studio Test",
				"type":    "Movie",
				"studios": []string{"Ridgeline Studios", "Emberlight Films"},
			},
		},
		{
			name: "empty studios list serializes as []",
			input: map[string]any{
				"Id":      "det5b",
				"Name":    "No Studios",
				"Type":    "Movie",
				"Studios": []any{},
			},
			expect: map[string]any{
				"id":   "det5b",
				"name": "No Studios",
				"type": "Movie",
			},
		},
		{
			name: "people capped at MaxPeopleInDetail",
			input: func() map[string]any {
				people := make([]any, 20)
				for i := 0; i < 20; i++ {
					people[i] = map[string]any{
						"Name": "Person " + strings.Repeat("A", i),
						"Type": "Actor",
						"Role": "Character",
					}
				}
				return map[string]any{
					"Id":     "det6",
					"Name":   "Many People",
					"Type":   "Movie",
					"People": people,
				}
			}(),
			expect: func() map[string]any {
				pl := make([]map[string]any, MaxPeopleInDetail)
				for i := 0; i < MaxPeopleInDetail; i++ {
					pl[i] = map[string]any{
						"name": "Person " + strings.Repeat("A", i),
						"type": "Actor",
						"role": "Character",
					}
				}
				return map[string]any{
					"id":               "det6",
					"name":             "Many People",
					"type":             "Movie",
					"people_total":     20,
					"people_truncated": true,
					"people":           pl,
					"notes":            []any{fmt.Sprintf("people lists the first %d of 20 cast and crew (pass people_limit up to %d for the full list).", MaxPeopleInDetail, MaxLimitCap)},
				}
			}(),
		},
		{
			name: "people cap preserves every Director and Writer past MaxPeopleInDetail",
			input: func() map[string]any {
				people := make([]any, 20)
				for i := 0; i < 18; i++ {
					people[i] = map[string]any{
						"Id":   fmt.Sprintf("actor-%d", i),
						"Name": fmt.Sprintf("Actor %d", i),
						"Type": "Actor",
						"Role": "Lead",
					}
				}
				people[18] = map[string]any{"Id": "dir-1", "Name": "Mira Solis", "Type": "Director"}
				people[19] = map[string]any{"Id": "wri-1", "Name": "Kenji Sato", "Type": "Writer"}
				return map[string]any{
					"Id":     "det6d",
					"Name":   "Crew At End",
					"Type":   "Movie",
					"People": people,
				}
			}(),
			expect: func() map[string]any {
				pl := make([]map[string]any, 0, MaxPeopleInDetail+2)
				for i := 0; i < MaxPeopleInDetail; i++ {
					pl = append(pl, map[string]any{
						"id":   fmt.Sprintf("actor-%d", i),
						"name": fmt.Sprintf("Actor %d", i),
						"type": "Actor",
						"role": "Lead",
					})
				}
				pl = append(pl,
					map[string]any{"id": "dir-1", "name": "Mira Solis", "type": "Director"},
					map[string]any{"id": "wri-1", "name": "Kenji Sato", "type": "Writer"},
				)
				return map[string]any{
					"id":               "det6d",
					"name":             "Crew At End",
					"type":             "Movie",
					"people_total":     20,
					"people_truncated": true,
					"people":           pl,
					"notes":            []any{fmt.Sprintf("people lists %d of 20 cast and crew (every Director and Writer plus the first %d other cast and crew; pass people_limit up to %d for the full list).", MaxPeopleInDetail+2, MaxPeopleInDetail, MaxLimitCap)},
				}
			}(),
		},
		{
			name: "people with fewer than max are all included",
			input: map[string]any{
				"Id":   "det6b",
				"Name": "Few People",
				"Type": "Movie",
				"People": []any{
					map[string]any{"Name": "Alice", "Type": "Actor", "Role": "Hero"},
					map[string]any{"Name": "Bob", "Type": "Director"},
				},
			},
			expect: map[string]any{
				"id":               "det6b",
				"name":             "Few People",
				"type":             "Movie",
				"people_total":     2,
				"people_truncated": false,
				"people": []map[string]any{
					{"name": "Alice", "type": "Actor", "role": "Hero"},
					{"name": "Bob", "type": "Director"},
				},
			},
		},
		{
			name: "person with empty role omits role field",
			input: map[string]any{
				"Id":   "det6c",
				"Name": "No Role",
				"Type": "Movie",
				"People": []any{
					map[string]any{"Name": "Charlie", "Type": "Writer", "Role": ""},
				},
			},
			expect: map[string]any{
				"id":               "det6c",
				"name":             "No Role",
				"type":             "Movie",
				"people_total":     1,
				"people_truncated": false,
				"people": []map[string]any{
					{"name": "Charlie", "type": "Writer"},
				},
			},
		},
		{
			name: "provider IDs and external URLs for Movie",
			input: map[string]any{
				"Id":   "det7",
				"Name": "Provider Test",
				"Type": "Movie",
				"ProviderIds": map[string]any{
					"Imdb": "tt1234567",
					"Tmdb": "12345",
					"Tvdb": "67890",
				},
			},
			expect: map[string]any{
				"id":   "det7",
				"name": "Provider Test",
				"type": "Movie",
				"provider_ids": map[string]string{
					"Imdb": "tt1234567",
					"Tmdb": "12345",
					"Tvdb": "67890",
				},
				"external_urls": map[string]string{
					"IMDb": "https://www.imdb.com/title/tt1234567",
					"TMDb": "https://www.themoviedb.org/movie/12345",
					"TVDB": "https://thetvdb.com/?id=67890&tab=movie",
				},
			},
		},
		{
			name: "provider URLs for Series use tv segment",
			input: map[string]any{
				"Id":   "det7b",
				"Name": "Series Providers",
				"Type": "Series",
				"ProviderIds": map[string]any{
					"Tmdb": "999",
				},
			},
			expect: map[string]any{
				"id":   "det7b",
				"name": "Series Providers",
				"type": "Series",
				"provider_ids": map[string]string{
					"Tmdb": "999",
				},
				"external_urls": map[string]string{
					"TMDb": "https://www.themoviedb.org/tv/999",
				},
			},
		},
		{
			name: "empty ProviderIds serializes as empty object",
			input: map[string]any{
				"Id":          "det7c",
				"Name":        "No Providers",
				"Type":        "Movie",
				"ProviderIds": map[string]any{},
			},
			expect: map[string]any{
				"id":   "det7c",
				"name": "No Providers",
				"type": "Movie",
			},
		},
		{
			name: "UserData with PlayCount and LastPlayedDate",
			input: map[string]any{
				"Id":   "det8",
				"Name": "User Data Detail",
				"Type": "Movie",
				"UserData": map[string]any{
					"Played":           true,
					"IsFavorite":       false,
					"PlayCount":        float64(3),
					"PlayedPercentage": float64(100),
					"LastPlayedDate":   "2024-06-15T14:30:00.0000000Z",
				},
			},
			expect: map[string]any{
				"id":   "det8",
				"name": "User Data Detail",
				"type": "Movie",
				"user_data": map[string]any{
					"played":            true,
					"favorite":          false,
					"play_count":        3,
					"played_percentage": float64(100),
					"last_played":       "2024-06-15",
				},
			},
		},
		{
			name: "UserData with zero PlayCount omits play_count",
			input: map[string]any{
				"Id":   "det8b",
				"Name": "Zero PlayCount",
				"Type": "Movie",
				"UserData": map[string]any{
					"Played":     false,
					"IsFavorite": false,
					"PlayCount":  float64(0),
				},
			},
			expect: map[string]any{
				"id":   "det8b",
				"name": "Zero PlayCount",
				"type": "Movie",
				"user_data": map[string]any{
					"played":   false,
					"favorite": false,
				},
			},
		},
		{
			name: "MediaSources with video, audio, and subtitle streams",
			input: map[string]any{
				"Id":   "det9",
				"Name": "Media Sources Test",
				"Type": "Movie",
				"MediaSources": []any{
					map[string]any{
						"Container": "mkv",
						"Path":      "/movies/test.mkv",
						"Bitrate":   float64(5000000),
						"Size":      float64(4194304000),
						"MediaStreams": []any{
							map[string]any{
								"Type":       "Video",
								"Codec":      "hevc",
								"Width":      float64(3840),
								"Height":     float64(2160),
								"Profile":    "Main 10",
								"BitDepth":   float64(10),
								"VideoRange": "HDR",
							},
							map[string]any{
								"Type":         "Audio",
								"Index":        float64(1),
								"Codec":        "truehd",
								"Channels":     float64(8),
								"Language":     "eng",
								"DisplayTitle": "TrueHD 7.1",
								"IsDefault":    true,
							},
							map[string]any{
								"Type":         "Audio",
								"Index":        float64(2),
								"Codec":        "aac",
								"Channels":     float64(2),
								"Language":     "spa",
								"DisplayTitle": "AAC Stereo",
								"IsDefault":    false,
							},
							map[string]any{
								"Type":         "Subtitle",
								"Index":        float64(3),
								"Codec":        "srt",
								"Language":     "eng",
								"DisplayTitle": "English",
								"IsExternal":   true,
								"IsDefault":    true,
								"IsForced":     false,
							},
							map[string]any{
								"Type":         "Subtitle",
								"Index":        float64(4),
								"Codec":        "ass",
								"Language":     "jpn",
								"DisplayTitle": "Japanese",
								"IsExternal":   false,
								"IsDefault":    false,
								"IsForced":     true,
							},
						},
					},
				},
			},
			expect: map[string]any{
				"id":   "det9",
				"name": "Media Sources Test",
				"type": "Movie",
				"media_sources": []map[string]any{
					{
						"is_default":      true,
						"container":       "mkv",
						"path":            "/movies/test.mkv",
						"bitrate_kbps":    int64(5000000) / UnitsPerKilo,
						"size_mb":         int64(4194304000) / BytesPerDecimalMB,
						"video_codec":     "hevc",
						"resolution":      "3840x2160",
						"video_profile":   "Main 10",
						"video_bit_depth": 10,
						"video_range":     "HDR",
						"audio_streams": []map[string]any{
							{
								"index":         1,
								"codec":         "truehd",
								"channels":      8,
								"language":      "eng",
								"display_title": "TrueHD 7.1",
								"is_default":    true,
							},
							{
								"index":         2,
								"codec":         "aac",
								"channels":      2,
								"language":      "spa",
								"display_title": "AAC Stereo",
							},
						},
						"subtitle_streams": []map[string]any{
							{
								"index":         3,
								"codec":         "srt",
								"language":      "eng",
								"display_title": "English",
								"is_external":   true,
								"is_default":    true,
							},
							{
								"index":         4,
								"codec":         "ass",
								"language":      "jpn",
								"display_title": "Japanese",
								"is_forced":     true,
							},
						},
					},
				},
			},
		},
		{
			name: "MediaSources with no streams",
			input: map[string]any{
				"Id":   "det9b",
				"Name": "No Streams",
				"Type": "Movie",
				"MediaSources": []any{
					map[string]any{
						"Container": "mp4",
					},
				},
			},
			expect: map[string]any{
				"id":   "det9b",
				"name": "No Streams",
				"type": "Movie",
				"media_sources": []map[string]any{
					{
						"is_default": true,
						"container":  "mp4",
					},
				},
			},
		},
		{
			// BaseItemDto has no FileName property, so a stray key of that
			// name is not read.
			name: "file path without file name",
			input: map[string]any{
				"Id":       "det10",
				"Name":     "File Path Test",
				"Type":     "Movie",
				"Path":     "/media/movies/test.mkv",
				"FileName": "test.mkv",
			},
			expect: map[string]any{
				"id":        "det10",
				"name":      "File Path Test",
				"type":      "Movie",
				"file_path": "/media/movies/test.mkv",
			},
		},
		{
			name: "album field",
			input: map[string]any{
				"Id":    "det11",
				"Name":  "Track Name",
				"Type":  "Audio",
				"Album": "My Album",
			},
			expect: map[string]any{
				"id":    "det11",
				"name":  "Track Name",
				"type":  "Audio",
				"album": "My Album",
			},
		},
		{
			name: "status field for series",
			input: map[string]any{
				"Id":     "det12",
				"Name":   "Ongoing Show",
				"Type":   "Series",
				"Status": "Continuing",
			},
			expect: map[string]any{
				"id":     "det12",
				"name":   "Ongoing Show",
				"type":   "Series",
				"status": "Continuing",
			},
		},
		{
			name: "has_subtitles and has_lyrics flags",
			input: map[string]any{
				"Id":           "det13",
				"Name":         "Subtitled",
				"Type":         "Movie",
				"HasSubtitles": true,
				"HasLyrics":    true,
			},
			expect: map[string]any{
				"id":            "det13",
				"name":          "Subtitled",
				"type":          "Movie",
				"has_subtitles": true,
				"has_lyrics":    true,
			},
		},
		{
			name: "false HasSubtitles emitted on video while false HasLyrics omitted",
			input: map[string]any{
				"Id":           "det13b",
				"Name":         "No Subs",
				"Type":         "Movie",
				"HasSubtitles": false,
				"HasLyrics":    false,
			},
			expect: map[string]any{
				"id":            "det13b",
				"name":          "No Subs",
				"type":          "Movie",
				"has_subtitles": false,
			},
		},
		{
			name: "false HasLyrics emitted on Audio while false HasSubtitles omitted",
			input: map[string]any{
				"Id":           "det13c",
				"Name":         "Instrumental",
				"Type":         "Audio",
				"HasSubtitles": false,
				"HasLyrics":    false,
			},
			expect: map[string]any{
				"id":         "det13c",
				"name":       "Instrumental",
				"type":       "Audio",
				"has_lyrics": false,
			},
		},
		{
			name: "false HasSubtitles and HasLyrics omitted on non-video non-audio",
			input: map[string]any{
				"Id":           "det13d",
				"Name":         "Series Entry",
				"Type":         "Series",
				"HasSubtitles": false,
				"HasLyrics":    false,
			},
			expect: map[string]any{
				"id":   "det13d",
				"name": "Series Entry",
				"type": "Series",
			},
		},
		{
			name: "video MediaSource without subtitles emits empty subtitle_streams",
			input: map[string]any{
				"Id":   "det13e",
				"Name": "No Subs",
				"Type": "Movie",
				"MediaSources": []any{
					map[string]any{
						"Container": "mkv",
						"MediaStreams": []any{
							map[string]any{"Type": "Video", "Codec": "h264", "Width": float64(1920), "Height": float64(1080)},
							map[string]any{"Type": "Audio", "Index": float64(1), "Codec": "flac", "Channels": float64(1), "Language": "jpn", "IsDefault": true},
						},
					},
				},
			},
			expect: map[string]any{
				"id":            "det13e",
				"name":          "No Subs",
				"type":          "Movie",
				"has_subtitles": false,
				"media_sources": []map[string]any{
					{
						"is_default":  true,
						"container":   "mkv",
						"video_codec": "h264",
						"resolution":  "1920x1080",
						"audio_streams": []map[string]any{
							{"index": 1, "codec": "flac", "channels": 1, "language": "jpn", "is_default": true},
						},
						"subtitle_streams": []any{},
					},
				},
			},
		},
		{
			name: "Audio item with embedded mjpeg cover art ignores pseudo-video stream",
			input: map[string]any{
				"Id":   "det13f",
				"Name": "Synthwave Track",
				"Type": "Audio",
				"MediaSources": []any{
					map[string]any{
						"Container": "flac",
						"MediaStreams": []any{
							map[string]any{"Type": "Audio", "Index": float64(0), "Codec": "flac", "Channels": float64(2), "IsDefault": true},
							map[string]any{"Type": "Video", "Index": float64(1), "Codec": "mjpeg", "Width": float64(1000), "Height": float64(1000)},
						},
					},
				},
			},
			expect: map[string]any{
				"id":         "det13f",
				"name":       "Synthwave Track",
				"type":       "Audio",
				"has_lyrics": false,
				"media_sources": []map[string]any{
					{
						"is_default": true,
						"container":  "flac",
						"audio_streams": []map[string]any{
							{"index": 0, "codec": "flac", "channels": 2, "is_default": true},
						},
					},
				},
			},
		},
		{
			name: "Movie with attached mjpeg cover art before real video stream picks real video",
			input: map[string]any{
				"Id":   "det13g",
				"Name": "Cover First",
				"Type": "Movie",
				"MediaSources": []any{
					map[string]any{
						"Container": "mkv",
						"MediaStreams": []any{
							map[string]any{"Type": "Video", "Index": float64(0), "Codec": "mjpeg", "Width": float64(600), "Height": float64(900)},
							map[string]any{"Type": "Video", "Index": float64(1), "Codec": "hevc", "Width": float64(3840), "Height": float64(2160)},
						},
					},
				},
			},
			expect: map[string]any{
				"id":            "det13g",
				"name":          "Cover First",
				"type":          "Movie",
				"has_subtitles": false,
				"media_sources": []map[string]any{
					{
						"is_default":       true,
						"container":        "mkv",
						"video_codec":      "hevc",
						"resolution":       "3840x2160",
						"subtitle_streams": []any{},
					},
				},
			},
		},
		{
			name: "child_count and recursive_item_count",
			input: map[string]any{
				"Id":                 "det14",
				"Name":               "Container",
				"Type":               "BoxSet",
				"ChildCount":         float64(5),
				"RecursiveItemCount": float64(42),
			},
			expect: map[string]any{
				"id":                   "det14",
				"name":                 "Container",
				"type":                 "BoxSet",
				"child_count":          5,
				"recursive_item_count": 42,
			},
		},
		{
			name: "zero child_count and recursive_item_count omitted",
			input: map[string]any{
				"Id":                 "det14b",
				"Name":               "Empty Container",
				"Type":               "BoxSet",
				"ChildCount":         float64(0),
				"RecursiveItemCount": float64(0),
			},
			expect: map[string]any{
				"id":   "det14b",
				"name": "Empty Container",
				"type": "BoxSet",
			},
		},
		{
			name: "resume position, stream spatial/DV/SDH fields, multi-version source IDs, remote trailers, and hierarchy IDs",
			input: map[string]any{
				"Id":            "det15",
				"Name":          "Night Ferry",
				"OriginalTitle": "Le Ferry de Nuit",
				"Type":          "Episode",
				"ParentId":      "season-2",
				"SeriesId":      "series-9",
				"SeasonId":      "season-2",
				"ExternalUrls": []any{
					map[string]any{"Name": "Official Site", "Url": "https://example.invalid/night-ferry"},
				},
				"LocalTrailerCount": float64(1),
				"RemoteTrailers": []any{
					map[string]any{"Name": "Teaser", "Url": "https://example.invalid/teaser"},
				},
				"UserData": map[string]any{
					"Played":                false,
					"IsFavorite":            true,
					"PlayedPercentage":      float64(45),
					"PlaybackPositionTicks": float64(37230000000),
				},
				"MediaSources": []any{
					map[string]any{
						"Id":        "src-4k",
						"Name":      "2160p DV",
						"Container": "mkv",
						"MediaStreams": []any{
							map[string]any{"Type": "Video", "Codec": "hevc", "BitRate": float64(24461000), "Width": float64(3840), "Height": float64(2160), "VideoRange": "HDR", "VideoRangeType": "DOVI", "DvProfile": float64(5)},
							map[string]any{"Type": "Audio", "Index": float64(1), "Codec": "eac3", "Profile": "Dolby Digital Plus + Dolby Atmos", "Channels": float64(6), "ChannelLayout": "5.1", "AudioSpatialFormat": "DolbyAtmos", "BitRate": float64(768000), "Title": "Original 5.1", "IsDefault": true},
							map[string]any{"Type": "Subtitle", "Index": float64(2), "Codec": "subrip", "Language": "eng", "Title": "English SDH", "IsHearingImpaired": true},
						},
					},
					map[string]any{
						"Id":        "src-1080p",
						"Name":      "1080p SDR",
						"Container": "mp4",
						"MediaStreams": []any{
							map[string]any{"Type": "Video", "Codec": "h264", "Width": float64(1920), "Height": float64(1080)},
							map[string]any{"Type": "Audio", "Index": float64(1), "Codec": "aac", "Channels": float64(2), "ChannelLayout": "stereo", "AudioSpatialFormat": "None"},
						},
					},
				},
			},
			expect: map[string]any{
				"id":                  "det15",
				"name":                "Night Ferry",
				"original_title":      "Le Ferry de Nuit",
				"type":                "Episode",
				"parent_id":           "season-2",
				"series_id":           "series-9",
				"season_id":           "season-2",
				"local_trailer_count": 1,
				"external_urls": map[string]any{
					"Official Site": "https://example.invalid/night-ferry",
				},
				"remote_trailers": []map[string]any{
					{"name": "Teaser", "url": "https://example.invalid/teaser"},
				},
				"user_data": map[string]any{
					"played":            false,
					"favorite":          true,
					"played_percentage": float64(45),
					"resume_position":   "1:02:03",
					"resume_ticks":      int64(37230000000),
				},
				"media_sources": []map[string]any{
					{
						"id":                 "src-4k",
						"name":               "2160p DV",
						"is_default":         true,
						"container":          "mkv",
						"video_codec":        "hevc",
						"video_bitrate_kbps": int64(24461),
						"resolution":         "3840x2160",
						"video_range":        "HDR",
						"video_range_type":   "DOVI",
						"dv_profile":         5,
						"audio_streams": []map[string]any{
							{
								"index":          1,
								"codec":          "eac3",
								"profile":        "Dolby Digital Plus + Dolby Atmos",
								"channels":       6,
								"channel_layout": "5.1",
								"spatial_format": "DolbyAtmos",
								"bitrate_kbps":   int64(768),
								"title":          "Original 5.1",
								"is_default":     true,
							},
						},
						"subtitle_streams": []map[string]any{
							{
								"index":               2,
								"codec":               "subrip",
								"language":            "eng",
								"title":               "English SDH",
								"is_hearing_impaired": true,
							},
						},
					},
					{
						"id":          "src-1080p",
						"name":        "1080p SDR",
						"container":   "mp4",
						"video_codec": "h264",
						"resolution":  "1920x1080",
						"audio_streams": []map[string]any{
							{
								"index":          1,
								"codec":          "aac",
								"channels":       2,
								"channel_layout": "stereo",
							},
						},
						"subtitle_streams": []any{},
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// The list and provider map fields are always present, as [] or {} when the item has none.
			for _, k := range []string{"genres", "tags", "studios", "locked_fields"} {
				if _, ok := tc.expect[k]; !ok {
					tc.expect[k] = []any{}
				}
			}
			for _, k := range []string{"provider_ids", "external_urls"} {
				if _, ok := tc.expect[k]; !ok {
					tc.expect[k] = map[string]any{}
				}
			}
			itemType, _ := tc.input["Type"].(string)
			if isDetailedVideoType(itemType) {
				if _, ok := tc.expect["has_subtitles"]; !ok {
					tc.expect["has_subtitles"] = false
				}
			}
			if itemType == "Audio" {
				if _, ok := tc.expect["has_lyrics"]; !ok {
					tc.expect["has_lyrics"] = false
				}
			}
			if (itemType == "Series" || itemType == "Season") && tc.input["MediaSources"] == nil {
				if _, ok := tc.expect["notes"]; !ok {
					tc.expect["notes"] = []any{"Series and Season items have no media files or streams of their own; streams live on individual episodes. For total disk size of a Series or Season, call jellyfin_analytics action=library_size with parent_id set to this Series or Season ID and type='Episode' instead of looping jellyfin_get_item. To inspect streams on one episode, list episodes with jellyfin_tv_shows action=episodes, then call jellyfin_get_item on one episode ID, and state in your answer that a Series or Season has no streams of its own and name the episode you inspected."}
				}
			}
			assertJSONEqual(t, DetailedItemFrom(tc.input), tc.expect)
		})
	}
}

func TestSessionFrom(t *testing.T) {
	// Activity times are instants, shown with the server zone's offset.
	inZone(t, time.FixedZone("UTC+9", 9*60*60))
	tests := []struct {
		name   string
		input  map[string]any
		expect map[string]any
	}{
		{
			name: "active session with NowPlayingItem and PlayState",
			input: map[string]any{
				"Id":               "sess-001",
				"UserName":         "alice",
				"Client":           "Jellyfin Web",
				"DeviceName":       "Chrome",
				"Capabilities":     map[string]any{"SupportsMediaControl": true},
				"LastActivityDate": "2024-08-01T12:30:45.1234567Z",
				"NowPlayingItem": map[string]any{
					"Id":           "item-99",
					"Name":         "Distant Orbits",
					"Type":         "Movie",
					"RunTimeTicks": float64(10200000000000), // big number
				},
				"PlayState": map[string]any{
					"IsPaused":      false,
					"IsMuted":       false,
					"CanSeek":       true,
					"PlayMethod":    "Transcode",
					"PositionTicks": float64(3600 * int64(TicksPerSecond)), // 1 hour
					"VolumeLevel":   float64(75),
					"RepeatMode":    "RepeatNone",
				},
				"TranscodingInfo": map[string]any{
					"VideoCodec":               "hevc",
					"AudioCodec":               "aac",
					"Container":                "mp4",
					"Bitrate":                  float64(1500000),
					"IsVideoDirect":            false,
					"IsAudioDirect":            true,
					"HardwareAccelerationType": "none",
					"TranscodeReasons":         []any{"VideoCodecNotSupported", "ContainerBitrateExceedsLimit"},
				},
			},
			expect: map[string]any{
				"session_id":             "sess-001",
				"user":                   "alice",
				"client":                 "Jellyfin Web",
				"device_name":            "Chrome",
				"supports_media_control": true,
				"last_activity":          "2024-08-01T21:30:45+09:00",
				"status":                 "playing",
				"now_playing": map[string]any{
					"id":              "item-99",
					"name":            "Distant Orbits",
					"type":            "Movie",
					"runtime_minutes": int64(10200000000000) / 600000000,
				},
				"play_state": map[string]any{
					"is_paused":        false,
					"is_muted":         false,
					"can_seek":         true,
					"play_method":      "Transcode",
					"position":         "1:00:00",
					"runtime":          "283:20:00",
					"position_seconds": int64(3600*TicksPerSecond) / TicksPerSecond,
					"position_ticks":   int64(3600 * TicksPerSecond),
					"volume":           75,
					"repeat_mode":      "RepeatNone",
				},
				"transcoding_info": map[string]any{
					"video_codec":       "hevc",
					"audio_codec":       "aac",
					"container":         "mp4",
					"bitrate_kbps":      int64(1500),
					"is_video_direct":   false,
					"is_audio_direct":   true,
					"hw_accel":          "software",
					"transcode_reasons": []string{"VideoCodecNotSupported", "ContainerBitrateExceedsLimit"},
				},
			},
		},
		{
			name: "remux episode session with series fields and stream indexes",
			input: map[string]any{
				"Id":               "sess-remux",
				"UserName":         "alice",
				"Client":           "Jellyfin Web",
				"DeviceName":       "Safari",
				"LastActivityDate": "2024-08-01T12:30:45.0000000Z",
				"NowPlayingItem": map[string]any{
					"Id":                "item-88",
					"Name":              "Harbor Lights",
					"Type":              "Episode",
					"SeriesName":        "Coastal Watch",
					"ParentIndexNumber": float64(2),
					"IndexNumber":       float64(5),
					"ProductionYear":    float64(2024),
				},
				"PlayState": map[string]any{
					"IsPaused":            false,
					"IsMuted":             true,
					"CanSeek":             true,
					"PlayMethod":          "Transcode",
					"AudioStreamIndex":    float64(1),
					"SubtitleStreamIndex": float64(3),
				},
				"TranscodingInfo": map[string]any{
					"VideoCodec":       "h264",
					"AudioCodec":       "aac",
					"Container":        "mp4",
					"Bitrate":          float64(0),
					"IsVideoDirect":    true,
					"IsAudioDirect":    true,
					"TranscodeReasons": []any{"ContainerNotSupported"},
				},
			},
			expect: map[string]any{
				"session_id":             "sess-remux",
				"user":                   "alice",
				"client":                 "Jellyfin Web",
				"device_name":            "Safari",
				"supports_media_control": false,
				"last_activity":          "2024-08-01T21:30:45+09:00",
				"status":                 "playing",
				"now_playing": map[string]any{
					"id":                  "item-88",
					"name":                "Harbor Lights",
					"type":                "Episode",
					"series_name":         "Coastal Watch",
					"parent_index_number": 2,
					"index_number":        5,
					"year":                2024,
				},
				"play_state": map[string]any{
					"is_paused":             false,
					"is_muted":              true,
					"can_seek":              true,
					"play_method":           "Transcode",
					"volume":                nil,
					"audio_stream_index":    1,
					"subtitle_stream_index": 3,
				},
				"transcoding_info": map[string]any{
					"video_codec":       "h264",
					"audio_codec":       "aac",
					"container":         "mp4",
					"is_video_direct":   true,
					"is_audio_direct":   true,
					"transcode_reasons": []string{"ContainerNotSupported"},
				},
			},
		},
		{
			name: "idle session without NowPlayingItem keeps PlayState without stale PlayMethod",
			input: map[string]any{
				"Id":               "sess-002",
				"PlayState":        map[string]any{"PlayMethod": "Transcode", "IsMuted": true, "RepeatMode": "RepeatNone"},
				"TranscodingInfo":  map[string]any{"IsVideoDirect": false},
				"UserName":         "bob",
				"Client":           "Android TV",
				"DeviceName":       "Living Room TV",
				"LastActivityDate": "2024-08-01T10:00:00.0000000Z",
			},
			expect: map[string]any{
				"session_id":             "sess-002",
				"user":                   "bob",
				"client":                 "Android TV",
				"device_name":            "Living Room TV",
				"supports_media_control": false,
				"last_activity":          "2024-08-01T19:00:00+09:00",
				"status":                 "connected",
				"play_state": map[string]any{
					"is_paused":   false,
					"is_muted":    true,
					"can_seek":    false,
					"volume":      nil,
					"repeat_mode": "RepeatNone",
				},
			},
		},
		{
			name: "paused session preserves zero volume and omits zero position",
			input: map[string]any{
				"Id":               "sess-003",
				"UserName":         "carol",
				"Client":           "iOS",
				"DeviceName":       "iPhone",
				"LastActivityDate": "2024-01-01T00:00:00Z",
				"NowPlayingItem": map[string]any{
					"Id":   "item-50",
					"Name": "Short Film",
					"Type": "Movie",
				},
				"PlayState": map[string]any{
					"IsPaused":      true,
					"IsMuted":       false,
					"CanSeek":       true,
					"PlayMethod":    "DirectPlay",
					"PositionTicks": float64(0),
					"VolumeLevel":   float64(0),
				},
			},
			expect: map[string]any{
				"session_id":             "sess-003",
				"user":                   "carol",
				"client":                 "iOS",
				"device_name":            "iPhone",
				"supports_media_control": false,
				"last_activity":          "2024-01-01T09:00:00+09:00",
				"status":                 "paused",
				"now_playing": map[string]any{
					"id":   "item-50",
					"name": "Short Film",
					"type": "Movie",
				},
				"play_state": map[string]any{
					"is_paused":   true,
					"is_muted":    false,
					"can_seek":    true,
					"play_method": "DirectPlay",
					"volume":      0,
				},
			},
		},
		{
			name: "music track session formats duration and keeps artists and album",
			input: map[string]any{
				"Id":               "sess-audio",
				"UserName":         "erin",
				"Client":           "Finamp",
				"DeviceName":       "Handheld Phone",
				"LastActivityDate": "2024-05-20T08:15:00Z",
				"NowPlayingItem": map[string]any{
					"Id":           "track-12",
					"Name":         "Silver Tide",
					"Type":         "Audio",
					"Artists":      []any{"Northwind"},
					"Album":        "Cold Current",
					"IndexNumber":  float64(4),
					"RunTimeTicks": float64(239 * int64(TicksPerSecond)),
				},
			},
			expect: map[string]any{
				"session_id":             "sess-audio",
				"user":                   "erin",
				"client":                 "Finamp",
				"device_name":            "Handheld Phone",
				"supports_media_control": false,
				"last_activity":          "2024-05-20T17:15:00+09:00",
				"status":                 "playing",
				"now_playing": map[string]any{
					"id":           "track-12",
					"name":         "Silver Tide",
					"type":         "Audio",
					"artists":      []string{"Northwind"},
					"album":        "Cold Current",
					"index_number": 4,
					"duration":     "3:59",
				},
			},
		},
		{
			name: "NowPlayingItem with zero RunTimeTicks omits runtime",
			input: map[string]any{
				"Id":                 "sess-004",
				"UserName":           "taro",
				"Client":             "Web",
				"ApplicationVersion": "10.10.7",
				"DeviceName":         "Firefox",
				"RemoteEndPoint":     "192.0.2.42",
				"LastActivityDate":   "2024-05-20T08:15:00Z",
				"NowPlayingItem": map[string]any{
					"Id":           "item-live",
					"Name":         "Live Stream",
					"Type":         "TvChannel",
					"RunTimeTicks": float64(0),
				},
			},
			expect: map[string]any{
				"session_id":             "sess-004",
				"user":                   "taro",
				"client":                 "Web",
				"app_version":            "10.10.7",
				"device_name":            "Firefox",
				"remote_ip":              "192.0.2.42",
				"supports_media_control": false,
				"last_activity":          "2024-05-20T17:15:00+09:00",
				"status":                 "playing",
				"now_playing": map[string]any{
					"id":   "item-live",
					"name": "Live Stream",
					"type": "TvChannel",
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertJSONEqual(t, SessionFrom(tc.input), tc.expect)
		})
	}
}

func TestSessionTranscodingBitrateKbps(t *testing.T) {
	for bps, wantKbps := range map[float64]int64{
		-1:       0,
		0:        0,
		999:      0,
		1000:     1,
		1500000:  1500,
		25000000: 25000,
	} {
		session := SessionFrom(map[string]any{
			"NowPlayingItem":  map[string]any{},
			"TranscodingInfo": map[string]any{"Bitrate": bps},
		})
		if got := session.TranscodingInfo.BitrateKbps; got != wantKbps {
			t.Errorf("Bitrate %v bps: got %d kbps, want %d", bps, got, wantKbps)
		}
	}
}

func TestLibrariesFrom(t *testing.T) {
	tests := []struct {
		name   string
		input  []map[string]any
		expect []map[string]any
	}{
		{
			name: "normal library with CollectionType and Locations",
			input: []map[string]any{
				{
					"Name":           "Movies",
					"CollectionType": "movies",
					"ItemId":         "lib-001",
					"Locations":      []any{"/media/movies", "/media/movies2"},
				},
			},
			expect: []map[string]any{
				{
					"name":            "Movies",
					"collection_type": "movies",
					"item_id":         "lib-001",
					"paths":           []string{"/media/movies", "/media/movies2"},
					"enabled":         true,
					"refresh_status":  "Idle",
				},
			},
		},
		{
			name: "empty CollectionType defaults to mixed",
			input: []map[string]any{
				{
					"Name":           "Mixed Library",
					"CollectionType": "",
					"ItemId":         "lib-002",
					"Locations":      []any{"/media/mixed"},
				},
			},
			expect: []map[string]any{
				{
					"name":            "Mixed Library",
					"collection_type": "mixed",
					"item_id":         "lib-002",
					"paths":           []string{"/media/mixed"},
					"enabled":         true,
					"refresh_status":  "Idle",
				},
			},
		},
		{
			name: "missing CollectionType defaults to mixed",
			input: []map[string]any{
				{
					"Name":   "No Type",
					"ItemId": "lib-003",
				},
			},
			expect: []map[string]any{
				{
					"name":            "No Type",
					"collection_type": "mixed",
					"item_id":         "lib-003",
					"enabled":         true,
					"refresh_status":  "Idle",
				},
			},
		},
		{
			name: "empty Locations omitted",
			input: []map[string]any{
				{
					"Name":           "Empty Loc",
					"CollectionType": "tvshows",
					"ItemId":         "lib-004",
					"Locations":      []any{},
				},
			},
			expect: []map[string]any{
				{
					"name":            "Empty Loc",
					"collection_type": "tvshows",
					"item_id":         "lib-004",
					"enabled":         true,
					"refresh_status":  "Idle",
				},
			},
		},
		{
			name:   "empty input list",
			input:  []map[string]any{},
			expect: []map[string]any{},
		},
		{
			name: "multiple libraries",
			input: []map[string]any{
				{
					"Name":           "Movies",
					"CollectionType": "movies",
					"ItemId":         "lib-a",
					"Locations":      []any{"/movies"},
				},
				{
					"Name":           "TV Shows",
					"CollectionType": "tvshows",
					"ItemId":         "lib-b",
					"Locations":      []any{"/tv"},
				},
			},
			expect: []map[string]any{
				{
					"name":            "Movies",
					"collection_type": "movies",
					"item_id":         "lib-a",
					"paths":           []string{"/movies"},
					"enabled":         true,
					"refresh_status":  "Idle",
				},
				{
					"name":            "TV Shows",
					"collection_type": "tvshows",
					"item_id":         "lib-b",
					"paths":           []string{"/tv"},
					"enabled":         true,
					"refresh_status":  "Idle",
				},
			},
		},
		{
			name: "disabled library and active scan with rounded progress",
			input: []map[string]any{
				{
					"Name":            "Archive",
					"CollectionType":  "movies",
					"ItemId":          "lib-disabled",
					"Locations":       []any{"/media/archive"},
					"LibraryOptions":  map[string]any{"Enabled": false},
					"RefreshStatus":   "Idle",
					"RefreshProgress": 0.0,
				},
				{
					"Name":            "Shows",
					"CollectionType":  "tvshows",
					"ItemId":          "lib-scanning",
					"Locations":       []any{"/media/shows"},
					"LibraryOptions":  map[string]any{"Enabled": true},
					"RefreshStatus":   "Active",
					"RefreshProgress": 42.678,
				},
				{
					"Name":            "Music",
					"CollectionType":  "music",
					"ItemId":          "lib-starting",
					"Locations":       []any{"/media/music"},
					"RefreshStatus":   "Active",
					"RefreshProgress": 0.0,
				},
			},
			expect: []map[string]any{
				{
					"name":            "Archive",
					"collection_type": "movies",
					"item_id":         "lib-disabled",
					"paths":           []string{"/media/archive"},
					"enabled":         false,
					"refresh_status":  "Idle",
				},
				{
					"name":             "Shows",
					"collection_type":  "tvshows",
					"item_id":          "lib-scanning",
					"paths":            []string{"/media/shows"},
					"enabled":          true,
					"refresh_status":   "Active",
					"refresh_progress": 42.7,
				},
				{
					"name":             "Music",
					"collection_type":  "music",
					"item_id":          "lib-starting",
					"paths":            []string{"/media/music"},
					"enabled":          true,
					"refresh_status":   "Active",
					"refresh_progress": 0.0,
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertJSONEqual(t, LibrariesFrom(tc.input), tc.expect)
		})
	}
}

func TestExtractUserSummary(t *testing.T) {
	// Activity times are instants, shown with the server zone's offset.
	inZone(t, time.FixedZone("UTC+9", 9*60*60))
	tests := []struct {
		name   string
		input  map[string]any
		expect map[string]any
	}{
		{
			name: "admin user",
			input: map[string]any{
				"Id":               "user-001",
				"Name":             "admin",
				"LastActivityDate": "2024-08-01T12:00:00.0000000Z",
				"LastLoginDate":    "2024-08-01T11:00:00.0000000Z",
				"Policy": map[string]any{
					"IsAdministrator": true,
					"IsDisabled":      false,
				},
			},
			expect: map[string]any{
				"id":            "user-001",
				"name":          "admin",
				"is_admin":      true,
				"is_disabled":   false,
				"is_hidden":     false,
				"last_activity": "2024-08-01T21:00:00+09:00",
				"last_login":    "2024-08-01T20:00:00+09:00",
			},
		},
		{
			name: "regular user",
			input: map[string]any{
				"Id":   "user-002",
				"Name": "viewer",
				"Policy": map[string]any{
					"IsAdministrator": false,
					"IsDisabled":      false,
					"IsHidden":        true,
				},
			},
			expect: map[string]any{
				"id":          "user-002",
				"name":        "viewer",
				"is_admin":    false,
				"is_disabled": false,
				"is_hidden":   true,
			},
		},
		{
			name: "disabled user",
			input: map[string]any{
				"Id":   "user-003",
				"Name": "blocked",
				"Policy": map[string]any{
					"IsAdministrator": false,
					"IsDisabled":      true,
				},
			},
			expect: map[string]any{
				"id":          "user-003",
				"name":        "blocked",
				"is_admin":    false,
				"is_disabled": true,
				"is_hidden":   false,
			},
		},
		{
			name: "user with no policy",
			input: map[string]any{
				"Id":   "user-004",
				"Name": "nopolicy",
			},
			expect: map[string]any{
				"id":          "user-004",
				"name":        "nopolicy",
				"is_admin":    false,
				"is_disabled": false,
				"is_hidden":   false,
			},
		},
		{
			name: "user with empty dates omits date fields",
			input: map[string]any{
				"Id":               "user-005",
				"Name":             "nodates",
				"LastActivityDate": "",
				"LastLoginDate":    "",
			},
			expect: map[string]any{
				"id":          "user-005",
				"name":        "nodates",
				"is_admin":    false,
				"is_disabled": false,
				"is_hidden":   false,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractUserSummary(tc.input)
			if !reflect.DeepEqual(got, tc.expect) {
				t.Errorf("ExtractUserSummary mismatch\n  got:    %v\n  expect: %v", got, tc.expect)
			}
		})
	}
}

func TestExtractDetailedUser(t *testing.T) {
	tests := []struct {
		name   string
		input  map[string]any
		expect map[string]any
	}{
		{
			name: "full user with policy, configuration, parental controls",
			input: map[string]any{
				"Id":          "du-001",
				"Name":        "fulluser",
				"HasPassword": true,
				"Policy": map[string]any{
					"IsAdministrator":          true,
					"IsDisabled":               false,
					"EnableAllFolders":         true,
					"MaxParentalRating":        float64(13),
					"BlockedTags":              []any{"horror", "gore"},
					"IsHidden":                 true,
					"EnableRemoteAccess":       false,
					"EnableContentDownloading": false,
					"EnableContentDeletion":    true,
					"AuthenticationProviderId": "Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider",
					"MaxActiveSessions":        float64(3),
					"RemoteClientBitrateLimit": float64(5000000),
					"InvalidLoginAttemptCount": float64(2),
				},
				"Configuration": map[string]any{
					"SubtitleLanguagePreference": "eng",
					"AudioLanguagePreference":    "eng",
					"SubtitleMode":               "Default",
					"PlayDefaultAudioTrack":      false,
					"EnableNextEpisodeAutoPlay":  false,
					"DisplayMissingEpisodes":     true,
				},
			},
			expect: map[string]any{
				"id":                          "du-001",
				"name":                        "fulluser",
				"is_admin":                    true,
				"is_disabled":                 false,
				"is_hidden":                   true,
				"enable_all_folders":          true,
				"max_parental_rating":         13,
				"blocked_tags":                []string{"horror", "gore"},
				"remote_access":               false,
				"enable_content_downloading":  false,
				"can_delete_content":          true,
				"authentication_provider_id":  "Jellyfin.Server.Implementations.Users.DefaultAuthenticationProvider",
				"authentication_provider":     "Default (local Jellyfin password)",
				"max_active_sessions":         3,
				"remote_bitrate_limit":        int64(5000000),
				"invalid_login_attempt_count": 2,
				"preferences": map[string]any{
					"subtitle_language":        "eng",
					"audio_language":           "eng",
					"subtitle_mode":            "Default",
					"play_default_audio":       false,
					"next_episode_auto_play":   false,
					"display_missing_episodes": true,
				},
			},
		},
		{
			name: "user with no policy",
			input: map[string]any{
				"Id":   "du-002",
				"Name": "nopolicy",
			},
			expect: map[string]any{
				"id":          "du-002",
				"name":        "nopolicy",
				"is_admin":    false,
				"is_disabled": false,
				"is_hidden":   false,
			},
		},
		{
			name: "user with EnableAllFolders false shows enabled_folders",
			input: map[string]any{
				"Id":   "du-003",
				"Name": "limited",
				"Policy": map[string]any{
					"IsAdministrator":    false,
					"EnableAllFolders":   false,
					"EnabledFolders":     []any{"lib-001", "lib-002"},
					"EnableRemoteAccess": true,
				},
			},
			expect: map[string]any{
				"id":                  "du-003",
				"name":                "limited",
				"is_admin":            false,
				"is_disabled":         false,
				"is_hidden":           false,
				"enable_all_folders":  false,
				"enabled_folders":     []string{"lib-001", "lib-002"},
				"max_parental_rating": nil,
				"blocked_tags":        []string{},
				"remote_access":       true,
			},
		},
		{
			name: "user with EnableAllFolders false and no folders",
			input: map[string]any{
				"Id":   "du-004",
				"Name": "noaccess",
				"Policy": map[string]any{
					"IsAdministrator":    false,
					"EnableAllFolders":   false,
					"EnableRemoteAccess": true,
				},
			},
			expect: map[string]any{
				"id":                  "du-004",
				"name":                "noaccess",
				"is_admin":            false,
				"is_disabled":         false,
				"is_hidden":           false,
				"enable_all_folders":  false,
				"enabled_folders":     []string{},
				"max_parental_rating": nil,
				"blocked_tags":        []string{},
				"remote_access":       true,
			},
		},
		{
			name: "user with EnableAllFolders true does not show enabled_folders",
			input: map[string]any{
				"Id":   "du-005",
				"Name": "allaccess",
				"Policy": map[string]any{
					"IsAdministrator":    false,
					"EnableAllFolders":   true,
					"EnabledFolders":     []any{"lib-001"},
					"EnableRemoteAccess": true,
				},
			},
			expect: map[string]any{
				"id":                  "du-005",
				"name":                "allaccess",
				"is_admin":            false,
				"is_disabled":         false,
				"is_hidden":           false,
				"enable_all_folders":  true,
				"max_parental_rating": nil,
				"blocked_tags":        []string{},
				"remote_access":       true,
			},
		},
		{
			// Jellyfin 12 sends HasPassword as a constant true.
			name: "HasPassword is not reported",
			input: map[string]any{
				"Id":          "du-006",
				"Name":        "withpass",
				"HasPassword": true,
			},
			expect: map[string]any{
				"id":          "du-006",
				"name":        "withpass",
				"is_admin":    false,
				"is_disabled": false,
				"is_hidden":   false,
			},
		},
		{
			name: "configuration with default values reports explicit preferences",
			input: map[string]any{
				"Id":   "du-007",
				"Name": "defaults",
				"Configuration": map[string]any{
					"PlayDefaultAudioTrack":     true,
					"EnableNextEpisodeAutoPlay": true,
					"DisplayMissingEpisodes":    false,
				},
			},
			expect: map[string]any{
				"id":          "du-007",
				"name":        "defaults",
				"is_admin":    false,
				"is_disabled": false,
				"is_hidden":   false,
				"preferences": map[string]any{
					"subtitle_language":        "",
					"audio_language":           "",
					"subtitle_mode":            "",
					"play_default_audio":       true,
					"next_episode_auto_play":   true,
					"display_missing_episodes": false,
				},
			},
		},
		{
			name: "configuration with partial preferences reports defaults alongside set fields",
			input: map[string]any{
				"Id":   "du-008",
				"Name": "partial",
				"Configuration": map[string]any{
					"SubtitleLanguagePreference": "jpn",
					"PlayDefaultAudioTrack":      true,
					"EnableNextEpisodeAutoPlay":  true,
				},
			},
			expect: map[string]any{
				"id":          "du-008",
				"name":        "partial",
				"is_admin":    false,
				"is_disabled": false,
				"is_hidden":   false,
				"preferences": map[string]any{
					"subtitle_language":        "jpn",
					"audio_language":           "",
					"subtitle_mode":            "",
					"play_default_audio":       true,
					"next_episode_auto_play":   true,
					"display_missing_episodes": false,
				},
			},
		},
		{
			name: "policy with IsHidden false includes explicit is_hidden false",
			input: map[string]any{
				"Id":   "du-009",
				"Name": "visible",
				"Policy": map[string]any{
					"IsAdministrator":       false,
					"IsHidden":              false,
					"EnableRemoteAccess":    true,
					"EnableContentDeletion": false,
					"EnableAllFolders":      true,
				},
			},
			expect: map[string]any{
				"id":                  "du-009",
				"name":                "visible",
				"is_admin":            false,
				"is_disabled":         false,
				"is_hidden":           false,
				"enable_all_folders":  true,
				"max_parental_rating": nil,
				"blocked_tags":        []string{},
				"remote_access":       true,
			},
		},
		{
			name: "policy with full permission fields",
			input: map[string]any{
				"Id":   "du-010",
				"Name": "household",
				"Policy": map[string]any{
					"IsAdministrator":                false,
					"EnableAllFolders":               true,
					"AllowedTags":                    []any{"family"},
					"BlockUnratedItems":              []any{"Movie"},
					"AccessSchedules":                []any{},
					"EnableLiveTvAccess":             true,
					"EnableLiveTvManagement":         false,
					"EnableMediaPlayback":            true,
					"EnableAudioPlaybackTranscoding": true,
					"EnableVideoPlaybackTranscoding": false,
					"EnablePlaybackRemuxing":         true,
					"EnableAllDevices":               false,
					"EnabledDevices":                 []any{"tv-1"},
					"MaxActiveSessions":              float64(0),
					"RemoteClientBitrateLimit":       float64(0),
					"SyncPlayAccess":                 "CreateAndJoinGroups",
				},
			},
			expect: map[string]any{
				"id":                                "du-010",
				"name":                              "household",
				"is_admin":                          false,
				"is_disabled":                       false,
				"is_hidden":                         false,
				"enable_all_folders":                true,
				"max_parental_rating":               nil,
				"blocked_tags":                      []string{},
				"allowed_tags":                      []string{"family"},
				"block_unrated_items":               []string{"Movie"},
				"access_schedules":                  []any{},
				"enable_live_tv_access":             true,
				"enable_live_tv_management":         false,
				"enable_media_playback":             true,
				"enable_audio_playback_transcoding": true,
				"enable_video_playback_transcoding": false,
				"enable_playback_remuxing":          true,
				"enable_all_devices":                false,
				"enabled_devices":                   []string{"tv-1"},
				"max_active_sessions":               0,
				"remote_bitrate_limit":              int64(0),
				"sync_play_access":                  "CreateAndJoinGroups",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractDetailedUser(tc.input)
			if !reflect.DeepEqual(got, tc.expect) {
				t.Errorf("ExtractDetailedUser mismatch\n  got:    %v\n  expect: %v", got, tc.expect)
			}
		})
	}
}

func TestItemsFrom(t *testing.T) {
	tests := []struct {
		name   string
		input  map[string]any
		expect []map[string]any
	}{
		{
			name: "normal paginated response with Items array",
			input: map[string]any{
				"TotalRecordCount": float64(2),
				"Items": []any{
					map[string]any{
						"Id":   "item-1",
						"Name": "First",
						"Type": "Movie",
					},
					map[string]any{
						"Id":   "item-2",
						"Name": "Second",
						"Type": "Series",
					},
				},
			},
			expect: []map[string]any{
				{
					"id":   "item-1",
					"name": "First",
					"type": "Movie",
				},
				{
					"id":   "item-2",
					"name": "Second",
					"type": "Series",
				},
			},
		},
		{
			name: "empty Items array",
			input: map[string]any{
				"TotalRecordCount": float64(0),
				"Items":            []any{},
			},
			expect: []map[string]any{},
		},
		{
			name:   "missing Items key",
			input:  map[string]any{},
			expect: []map[string]any{},
		},
		{
			name: "Items with nil entries are skipped",
			input: map[string]any{
				"Items": []any{
					map[string]any{
						"Id":   "valid",
						"Name": "Valid Item",
						"Type": "Movie",
					},
					nil,
					"not-a-map",
				},
			},
			expect: []map[string]any{
				{
					"id":   "valid",
					"name": "Valid Item",
					"type": "Movie",
				},
			},
		},
		{
			name: "Items values are processed through MediaItemFrom",
			input: map[string]any{
				"Items": []any{
					map[string]any{
						"Id":             "full-item",
						"Name":           "Full",
						"Type":           "Movie",
						"ProductionYear": float64(2024),
						"RunTimeTicks":   float64(2 * int64(TicksPerMinute)),
					},
				},
			},
			expect: []map[string]any{
				{
					"id":              "full-item",
					"name":            "Full",
					"type":            "Movie",
					"year":            2024,
					"runtime_minutes": int64(2),
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertJSONEqual(t, ItemsFrom(tc.input), tc.expect)
		})
	}
}

// assertJSONEqual compares got and want by the JSON they encode to, so a typed
// result can be checked against a map literal of the fields it must show.
func assertJSONEqual(t *testing.T, got, want any) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshaling got: %v", err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshaling want: %v", err)
	}
	var gotValue, wantValue any
	if err := json.Unmarshal(gotJSON, &gotValue); err != nil {
		t.Fatalf("unmarshaling got: %v", err)
	}
	if err := json.Unmarshal(wantJSON, &wantValue); err != nil {
		t.Fatalf("unmarshaling want: %v", err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("JSON mismatch\n  got:  %s\n  want: %s", gotJSON, wantJSON)
	}
}

// The details carry the day the item was added and, for HDR video, the HDR
// format; a format Jellyfin reports as Unknown is left out.
func TestDetailedItemFrom_DateAddedAndVideoRangeType(t *testing.T) {
	inZone(t, time.UTC)
	source := func(rangeType string) map[string]any {
		return map[string]any{
			"Id": "hdr-1", "Name": "HDR Test", "Type": "Movie",
			"DateCreated": "2026-03-10T12:00:00.1234567Z",
			"MediaSources": []any{map[string]any{
				"Container":    "mkv",
				"MediaStreams": []any{map[string]any{"Type": "Video", "Codec": "hevc", "VideoRange": "HDR", "VideoRangeType": rangeType}},
			}},
		}
	}
	item := DetailedItemFrom(source("DOVIWithHDR10"))
	if item.DateAdded != "2026-03-10" {
		t.Errorf("date_added = %q, want 2026-03-10", item.DateAdded)
	}
	if len(item.MediaSources) != 1 || item.MediaSources[0].VideoRangeType != "DOVIWithHDR10" || item.MediaSources[0].VideoRange != "HDR" {
		t.Errorf("media_sources = %+v", item.MediaSources)
	}
	if got := DetailedItemFrom(source("Unknown")).MediaSources[0].VideoRangeType; got != "" {
		t.Errorf("video_range_type = %q for Unknown, want none", got)
	}

	// A dual-layer file keeps the primary (first) video stream rather than
	// letting a 1080p enhancement layer overwrite the 4K base layer.
	dual := DetailedItemFrom(map[string]any{
		"Id": "dv-7", "Name": "Dual Layer", "Type": "Movie",
		"MediaSources": []any{map[string]any{
			"Container": "mkv",
			"MediaStreams": []any{
				map[string]any{"Type": "Video", "Codec": "hevc", "Width": float64(3840), "Height": float64(2160), "Profile": "Main 10", "BitDepth": float64(10), "VideoRange": "HDR", "VideoRangeType": "DOVIWithEL"},
				map[string]any{"Type": "Video", "Codec": "hevc", "Width": float64(1920), "Height": float64(1080), "Profile": "Main 10", "BitDepth": float64(10), "VideoRange": "SDR", "VideoRangeType": "Unknown"},
			},
		}},
	})
	if ms := dual.MediaSources[0]; ms.Resolution != "3840x2160" || ms.VideoRange != "HDR" || ms.VideoRangeType != "DOVIWithEL" {
		t.Errorf("dual-layer media source = %+v, want 3840x2160 HDR DOVIWithEL", ms)
	}
}

// A series keeps its EndDate out of the compact item: without a StartDate it
// is a calendar day, not the end of a broadcast.
func TestMediaItemFrom_SeriesEndDateIsNotAnEndTime(t *testing.T) {
	item := MediaItemFrom(map[string]any{"Id": "s1", "Name": "Show", "Type": "Series", "EndDate": "2020-05-01T00:00:00.0000000Z"})
	if item.EndTime != "" || item.StartTime != "" {
		t.Errorf("series item = %+v, want no start_time or end_time", item)
	}
}

// Music items carry who they are by and, for a track, its exact length:
// whole minutes show a 3:59 track as 3 and drop anything under a minute.
func TestMediaItemFrom_MusicArtistsAlbumAndTrackLength(t *testing.T) {
	sec := func(s int64) float64 { return float64(s * TicksPerSecond) }
	tests := []struct {
		name  string
		input map[string]any
		want  MediaItem
	}{
		{
			name:  "track by its album artist",
			input: map[string]any{"Id": "a1", "Name": "Track A", "Type": "Audio", "RunTimeTicks": sec(239), "Artists": []any{"Artist A"}, "AlbumArtist": "Artist A", "Album": "Album A"},
			want:  MediaItem{ID: "a1", Name: "Track A", Type: "Audio", Duration: "3:59", Artists: []string{"Artist A"}, Album: "Album A"},
		},
		{
			name:  "compilation track keeps the differing album artist",
			input: map[string]any{"Id": "a2", "Name": "Track B", "Type": "Audio", "RunTimeTicks": sec(45), "Artists": []any{"Artist A", "Artist B"}, "AlbumArtist": "Various Artists", "Album": "Album B"},
			want:  MediaItem{ID: "a2", Name: "Track B", Type: "Audio", Duration: "0:45", Artists: []string{"Artist A", "Artist B"}, AlbumArtist: "Various Artists", Album: "Album B"},
		},
		{
			name:  "long track rounds to the nearest second and shows hours",
			input: map[string]any{"Id": "a3", "Name": "Track C", "Type": "Audio", "RunTimeTicks": float64(3723*TicksPerSecond + 6_000_000)},
			want:  MediaItem{ID: "a3", Name: "Track C", Type: "Audio", Duration: "1:02:04"},
		},
		{
			name:  "album gives its exact length and has no album field",
			input: map[string]any{"Id": "b1", "Name": "Album A", "Type": "MusicAlbum", "RunTimeTicks": sec(775), "Artists": []any{"Artist A"}, "AlbumArtist": "Artist A", "Album": "ignored"},
			want:  MediaItem{ID: "b1", Name: "Album A", Type: "MusicAlbum", Duration: "12:55", Artists: []string{"Artist A"}},
		},
		{
			name:  "track exposes explicit HasLyrics true and false",
			input: map[string]any{"Id": "a4", "Name": "Track D", "Type": "Audio", "HasLyrics": true},
			want:  MediaItem{ID: "a4", Name: "Track D", Type: "Audio", HasLyrics: BoolPtr(true)},
		},
		{
			name:  "track exposes explicit HasLyrics false",
			input: map[string]any{"Id": "a5", "Name": "Track E", "Type": "Audio", "HasLyrics": false},
			want:  MediaItem{ID: "a5", Name: "Track E", Type: "Audio", HasLyrics: BoolPtr(false)},
		},
		{
			name:  "a film is unchanged even if it carries music fields",
			input: map[string]any{"Id": "m1", "Name": "Movie A", "Type": "Movie", "RunTimeTicks": sec(239), "Artists": []any{"Artist A"}, "Album": "Album A"},
			want:  MediaItem{ID: "m1", Name: "Movie A", Type: "Movie", RuntimeMinutes: 3},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := MediaItemFrom(tt.input)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
	detailed := DetailedItemFrom(tests[1].input)
	if detailed.Duration != "0:45" || detailed.AlbumArtist != "Various Artists" || detailed.RuntimeMinutes != 0 || len(detailed.Artists) != 2 || detailed.Album != "Album B" {
		t.Errorf("detailed item: %+v", detailed)
	}
}

func TestPlaybackSourceFrom_IncludesStreamsAndStripsTokenBearingURL(t *testing.T) {
	src := PlaybackSourceFrom(map[string]any{
		"Id":                         "src-1",
		"Name":                       "Sunward Drift 2160p",
		"Container":                  "mkv",
		"VideoType":                  "VideoFile",
		"Size":                       float64(31_000_000_000),
		"Bitrate":                    float64(25_000_000),
		"SupportsDirectPlay":         false,
		"SupportsDirectStream":       true,
		"SupportsTranscoding":        true,
		"TranscodingContainer":       "ts",
		"TranscodingUrl":             "/Videos/src-1/main.m3u8?api_key=secret123&TranscodeReasons=VideoCodecNotSupported,AudioCodecNotSupported",
		"DefaultAudioStreamIndex":    float64(2),
		"DefaultSubtitleStreamIndex": float64(0),
		"MediaStreams": []any{
			map[string]any{"Index": float64(0), "Type": "Subtitle", "Codec": "subrip", "Language": "eng", "DisplayTitle": "English", "IsExternal": true},
			map[string]any{"Index": float64(1), "Type": "Video", "Codec": "hevc", "Width": float64(3840), "Height": float64(1606), "BitDepth": float64(10), "VideoRange": "HDR", "VideoRangeType": "DOVI", "DisplayTitle": "4K HEVC Dolby Vision"},
			map[string]any{"Index": float64(2), "Type": "Audio", "Codec": "eac3", "Channels": float64(6), "Language": "eng", "IsDefault": true, "DisplayTitle": "English 5.1"},
		},
	})
	if !src.WillTranscode || src.TranscodingContainer != "ts" || len(src.TranscodeReasons) != 2 || src.TranscodeReasons[0] != "VideoCodecNotSupported" {
		t.Errorf("transcode fields = %+v", src)
	}
	if src.VideoCodec != "hevc" || src.Resolution != "3840x1606" || src.VideoRangeType != "DOVI" || src.VideoDisplayTitle != "4K HEVC Dolby Vision" {
		t.Errorf("video fields = %+v", src)
	}
	if src.DefaultAudioStreamIndex == nil || *src.DefaultAudioStreamIndex != 2 || src.DefaultSubtitleStreamIndex == nil || *src.DefaultSubtitleStreamIndex != 0 {
		t.Errorf("default stream indexes = %v / %v", src.DefaultAudioStreamIndex, src.DefaultSubtitleStreamIndex)
	}
	if len(src.AudioStreams) != 1 || src.SubtitleStreams == nil || len(*src.SubtitleStreams) != 1 {
		t.Errorf("audio/subtitle streams = %+v / %+v", src.AudioStreams, src.SubtitleStreams)
	}
}

func TestRemoteTrailersFrom(t *testing.T) {
	got := RemoteTrailersFrom(map[string]any{
		"RemoteTrailers": []any{
			map[string]any{"Name": "Official Trailer", "Url": "https://www.youtube.com/watch?v=abc123"},
			map[string]any{"Url": "https://www.youtube.com/watch?v=def456"},
			map[string]any{"Name": "Empty URL"},
			"malformed",
		},
	})
	want := []RemoteTrailerInfo{
		{Name: "Official Trailer", URL: "https://www.youtube.com/watch?v=abc123"},
		{URL: "https://www.youtube.com/watch?v=def456"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if empty := RemoteTrailersFrom(nil); empty == nil || len(empty) != 0 {
		t.Errorf("empty = %#v, want non-nil empty slice", empty)
	}
}
