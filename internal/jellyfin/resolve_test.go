package jellyfin

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strings"
	"testing"
)

var _ Client = stubResolveClient{}

type stubResolveClient struct {
	get       func(endpoint string, dest any) error
	getParams func(endpoint string, params url.Values, dest any) error
	userName  string
}

func (s stubResolveClient) Get(_ context.Context, endpoint string, params url.Values, dest any) error {
	if s.getParams != nil {
		return s.getParams(endpoint, params, dest)
	}
	if s.get != nil {
		return s.get(endpoint, dest)
	}
	return nil
}
func (stubResolveClient) GetRaw(context.Context, string, url.Values) (string, error) { return "", nil }
func (stubResolveClient) Post(context.Context, string, url.Values, any, any) error   { return nil }
func (stubResolveClient) PostNoContent(context.Context, string, url.Values, any) error {
	return nil
}
func (stubResolveClient) PostRaw(context.Context, string, url.Values, io.Reader, int64, string) error {
	return nil
}
func (stubResolveClient) PostRawJSON(context.Context, string, url.Values, io.Reader, int64, string, any) error {
	return nil
}
func (stubResolveClient) Del(context.Context, string, url.Values) error { return nil }
func (stubResolveClient) DoRequest(context.Context, string, string, url.Values, any) ([]byte, error) {
	return nil, nil
}
func (stubResolveClient) GetUserID(context.Context) (string, error) { return "u1", nil }
func (s stubResolveClient) CachedUserName() string                  { return s.userName }
func (stubResolveClient) IsCallerToken(string) bool                 { return false }
func (stubResolveClient) ServerVersion(context.Context) (ServerVersion, error) {
	return ServerVersion{Major: 12, Minor: 1}, nil
}
func (stubResolveClient) BaseURL() string { return "http://localhost:8096" }

func fillJSON(v any, dest any) error {
	return JSONInto(v, dest)
}

func TestIsJellyfinID(t *testing.T) {
	for _, valid := range []string{
		"a1b2c3d4e5f60718293a4b5c6d7e8f90",
		"A1B2C3D4-E5F6-0718-293A-4B5C6D7E8F90",
	} {
		if !IsJellyfinID(valid) {
			t.Errorf("IsJellyfinID(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{
		"",
		"Movies",
		"lib-1",
		"g1b2c3d4e5f60718293a4b5c6d7e8f90",
		"a1b2-c3d4-e5f6-0718-293a-4b5c-6d7e-8f90",
		"a1b2c3d4-e5f60718-293a-4b5c-6d7e8f90",
	} {
		if IsJellyfinID(invalid) {
			t.Errorf("IsJellyfinID(%q) = true, want false", invalid)
		}
	}
}

func TestResolveLibraryID(t *testing.T) {
	calls := 0
	client := stubResolveClient{get: func(endpoint string, dest any) error {
		calls++
		return fillJSON([]map[string]any{
			{"Name": "Movies", "ItemId": "11111111111111111111111111111111"},
			{"Name": "TV Shows", "ItemId": "22222222222222222222222222222222"},
			{"Name": "Anime", "ItemId": "33333333333333333333333333333333"},
			{"Name": "anime", "ItemId": "44444444444444444444444444444444"},
		}, dest)
	}}

	// UUID bypasses HTTP entirely
	uuid := "a1b2c3d4-e5f6-0718-293a-4b5c6d7e8f90"
	got, err := ResolveLibraryID(context.Background(), client, uuid)
	if err != nil || got != uuid || calls != 0 {
		t.Fatalf("UUID resolve = (%q, %v), calls=%d", got, err, calls)
	}

	// Case-insensitive unique name
	got, err = ResolveLibraryID(context.Background(), client, "tv shows")
	if err != nil || got != "22222222222222222222222222222222" {
		t.Errorf("case-insensitive resolve = (%q, %v)", got, err)
	}

	// Exact case disambiguates case-colliding libraries ("Anime" vs "anime")
	got, err = ResolveLibraryID(context.Background(), client, "Anime")
	if err != nil || got != "33333333333333333333333333333333" {
		t.Errorf("exact-case resolve = (%q, %v)", got, err)
	}

	// Ambiguous case-insensitive ("ANIME") returns error
	if _, err := ResolveLibraryID(context.Background(), client, "ANIME"); err == nil || !strings.Contains(err.Error(), "matches multiple libraries") {
		t.Errorf("ambiguous resolve err = %v", err)
	}

	// Missing library lists available names
	if _, err := ResolveLibraryID(context.Background(), client, "Documentaries"); err == nil || !strings.Contains(err.Error(), "Movies") {
		t.Errorf("missing library err = %v", err)
	}
}

func TestResolveUser(t *testing.T) {
	const directUUID = "cccccccc111111112222222233333333"
	var seen []string
	client := stubResolveClient{get: func(endpoint string, dest any) error {
		seen = append(seen, endpoint)
		switch endpoint {
		case "/Users/" + directUUID:
			return fillJSON(map[string]any{"Id": directUUID, "Name": "DirectUser"}, dest)
		case "/Users":
			return fillJSON([]map[string]any{
				{"Id": "aaaaaaaa111111112222222233333333", "Name": "UserA"},
				{"Id": "bbbbbbbb111111112222222233333333", "Name": "UserB"},
			}, dest)
		default:
			t.Errorf("unexpected GET %s (must not send non-GUID username to /Users/{id})", endpoint)
			return &APIError{StatusCode: 400}
		}
	}}

	seen = nil
	id, name, _, err := ResolveUser(context.Background(), client, "usera")
	if err != nil || id != "aaaaaaaa111111112222222233333333" || name != "UserA" {
		t.Errorf("ResolveUser(usera) = (%q, %q, %v)", id, name, err)
	}
	if !slices.Equal(seen, []string{"/Users"}) {
		t.Errorf("ResolveUser(usera) endpoints = %v, want [/Users]", seen)
	}

	seen = nil
	id, name, _, err = ResolveUser(context.Background(), client, directUUID)
	if err != nil || id != directUUID || name != "DirectUser" {
		t.Errorf("ResolveUser(directUUID) = (%q, %q, %v)", id, name, err)
	}
	if !slices.Equal(seen, []string{"/Users/" + directUUID}) {
		t.Errorf("ResolveUser(directUUID) endpoints = %v, want [/Users/%s]", seen, directUUID)
	}

	seen = nil
	if _, _, _, err := ResolveUser(context.Background(), client, "ghost"); err == nil || !strings.Contains(err.Error(), "UserA") {
		t.Errorf("ResolveUser(ghost) err = %v", err)
	}
	if !slices.Equal(seen, []string{"/Users"}) {
		t.Errorf("ResolveUser(ghost) endpoints = %v, want [/Users]", seen)
	}

	// Minimal mock without /Users falls back to /Users/{id}.
	fallbackClient := stubResolveClient{get: func(endpoint string, dest any) error {
		if endpoint == "/Users/u-direct" {
			return fillJSON(map[string]any{"Id": "u-direct", "Name": "FallbackUser"}, dest)
		}
		return nil
	}}
	if id, name, _, err := ResolveUser(context.Background(), fallbackClient, "u-direct"); err != nil || id != "u-direct" || name != "FallbackUser" {
		t.Errorf("ResolveUser fallback = (%q, %q, %v)", id, name, err)
	}

	// Auth/server APIErrors propagate rather than silently falling back to raw strings.
	authErrClient := stubResolveClient{get: func(_ string, _ any) error {
		return &APIError{StatusCode: 401}
	}}
	if _, err := ResolveLibraryID(context.Background(), authErrClient, "Movies"); err == nil {
		t.Error("ResolveLibraryID swallowed 401 APIError")
	}
	if _, err := ResolveUserID(context.Background(), authErrClient, "UserA"); err == nil {
		t.Error("ResolveUserID swallowed 401 APIError")
	}

	ids, names, err := ResolveLibraryIDs(context.Background(), stubResolveClient{get: func(_ string, dest any) error {
		return fillJSON([]map[string]any{{"Name": "Movies", "ItemId": "lib-m"}}, dest)
	}}, []string{"movies"})
	if err != nil || !slices.Equal(ids, []string{"lib-m"}) || names["lib-m"] != "Movies" {
		t.Errorf("ResolveLibraryIDs = (%v, %v, %v)", ids, names, err)
	}
}

func TestResolveSeriesAndPlaylistID(t *testing.T) {
	calls := 0
	seriesClient := stubResolveClient{get: func(endpoint string, dest any) error {
		calls++
		if endpoint != "/Items" {
			t.Fatalf("unexpected endpoint %s", endpoint)
		}
		return fillJSON(map[string]any{
			"Items": []map[string]any{
				{"Id": "20000000000000000000000000000001", "Name": "Series Alpha", "ProductionYear": 2022},
				{"Id": "20000000000000000000000000000002", "Name": "Remake Show", "ProductionYear": 2001},
				{"Id": "20000000000000000000000000000003", "Name": "Remake Show", "ProductionYear": 2005},
			},
			"TotalRecordCount": 3,
		}, dest)
	}}

	// GUID bypasses network call.
	guid := "20000000000000000000000000000001"
	if got, err := ResolveSeriesID(context.Background(), seriesClient, "u1", guid); err != nil || got != guid || calls != 0 {
		t.Fatalf("GUID fast-path = (%q, %v), calls=%d", got, err, calls)
	}

	// Case-insensitive series name resolution.
	if got, err := ResolveSeriesID(context.Background(), seriesClient, "u1", "series alpha"); err != nil || got != guid {
		t.Errorf("ResolveSeriesID(series alpha) = (%q, %v), want %q", got, err, guid)
	}

	// Ambiguous series name lists years and IDs, and passing "Name (YYYY)" resolves cleanly.
	if _, err := ResolveSeriesID(context.Background(), seriesClient, "u1", "Remake Show"); err == nil || !strings.Contains(err.Error(), "2001") || !strings.Contains(err.Error(), "2005") {
		t.Errorf("ResolveSeriesID(Remake Show) err = %v, want disambiguation with years", err)
	}
	if got, err := ResolveSeriesID(context.Background(), seriesClient, "u1", "Remake Show (2005)"); err != nil || got != "20000000000000000000000000000003" {
		t.Errorf("ResolveSeriesID(Remake Show (2005)) = (%q, %v), want 2005 series ID", got, err)
	}
	if got, err := ResolveSeriesID(context.Background(), seriesClient, "u1", "remake show (2001)"); err != nil || got != "20000000000000000000000000000002" {
		t.Errorf("ResolveSeriesID(remake show (2001)) = (%q, %v), want 2001 series ID", got, err)
	}

	// Punctuation-sensitive SearchTerm returning 0 items falls back to full series listing.
	punctSeriesClient := stubResolveClient{getParams: func(_ string, params url.Values, dest any) error {
		if params.Get("SearchTerm") != "" {
			return fillJSON(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		}
		return fillJSON(map[string]any{
			"Items": []map[string]any{
				{"Id": "20000000000000000000000000000009", "Name": "A. & B. Story", "ProductionYear": 2024},
			},
			"TotalRecordCount": 1,
		}, dest)
	}}
	if got, err := ResolveSeriesID(context.Background(), punctSeriesClient, "u1", "A. & B. Story"); err != nil || got != "20000000000000000000000000000009" {
		t.Errorf("ResolveSeriesID fallback after empty SearchTerm = (%q, %v)", got, err)
	}

	// Collection (BoxSet) resolution: exact, case-insensitive, missing with available list.
	collectionClient := stubResolveClient{getParams: func(_ string, params url.Values, dest any) error {
		if params.Get("IncludeItemTypes") != "BoxSet" {
			t.Errorf("expected IncludeItemTypes=BoxSet, got %q", params.Get("IncludeItemTypes"))
		}
		return fillJSON(map[string]any{
			"Items": []map[string]any{
				{"Id": "50000000000000000000000000000001", "Name": "Sci-Fi Essentials"},
				{"Id": "50000000000000000000000000000002", "Name": "Classic Picks"},
			},
			"TotalRecordCount": 2,
		}, dest)
	}}
	if got, err := ResolveCollectionID(context.Background(), collectionClient, "u1", "sci-fi essentials"); err != nil || got != "50000000000000000000000000000001" {
		t.Errorf("ResolveCollectionID(sci-fi essentials) = (%q, %v)", got, err)
	}
	if _, err := ResolveCollectionID(context.Background(), collectionClient, "u1", "Horror Classics"); err == nil || !strings.Contains(err.Error(), "Sci-Fi Essentials") {
		t.Errorf("ResolveCollectionID(Horror Classics) err = %v, want available collections", err)
	}

	// UUID collection resolution verifies existence and Type == "BoxSet".
	collectionUUIDClient := stubResolveClient{get: func(endpoint string, dest any) error {
		switch endpoint {
		case "/Items/50000000000000000000000000000001":
			return fillJSON(map[string]any{"Id": "50000000000000000000000000000001", "Name": "Sci-Fi Essentials", "Type": "BoxSet"}, dest)
		case "/Items/60000000000000000000000000000001":
			return fillJSON(map[string]any{"Id": "60000000000000000000000000000001", "Name": "Copper Tide", "Type": "Movie"}, dest)
		case "/Items/70000000000000000000000000000001":
			return &APIError{StatusCode: 404}
		}
		return nil
	}}
	if id, cname, err := ResolveCollection(context.Background(), collectionUUIDClient, "u1", "50000000000000000000000000000001"); err != nil || id != "50000000000000000000000000000001" || cname != "Sci-Fi Essentials" {
		t.Errorf("ResolveCollection(BoxSet UUID) = (%q, %q, %v)", id, cname, err)
	}
	if _, _, err := ResolveCollection(context.Background(), collectionUUIDClient, "u1", "60000000000000000000000000000001"); err == nil || !strings.Contains(err.Error(), "is a Movie, not a BoxSet collection") {
		t.Errorf("ResolveCollection(Movie UUID) err = %v, want non-BoxSet error", err)
	}
	if _, _, err := ResolveCollection(context.Background(), collectionUUIDClient, "u1", "70000000000000000000000000000001"); err == nil || !strings.Contains(err.Error(), "no collection has ID") {
		t.Errorf("ResolveCollection(404 UUID) err = %v, want not-found error", err)
	}

	// Playlist resolution: exact, case-insensitive, missing with available list.
	playlistClient := stubResolveClient{get: func(_ string, dest any) error {
		return fillJSON(map[string]any{
			"Items": []map[string]any{
				{"Id": "40000000000000000000000000000001", "Name": "Late Night Synth"},
				{"Id": "40000000000000000000000000000002", "Name": "Chill"},
				{"Id": "40000000000000000000000000000003", "Name": "chill"},
			},
			"TotalRecordCount": 3,
		}, dest)
	}}
	if got, err := ResolvePlaylistID(context.Background(), playlistClient, "u1", "late night synth"); err != nil || got != "40000000000000000000000000000001" {
		t.Errorf("ResolvePlaylistID(late night synth) = (%q, %v)", got, err)
	}
	if got, err := ResolvePlaylistID(context.Background(), playlistClient, "u1", "Chill"); err != nil || got != "40000000000000000000000000000002" {
		t.Errorf("ResolvePlaylistID(Chill) = (%q, %v)", got, err)
	}
	if _, err := ResolvePlaylistID(context.Background(), playlistClient, "u1", "CHILL"); err == nil || !strings.Contains(err.Error(), "matches multiple playlists") {
		t.Errorf("ResolvePlaylistID(CHILL) err = %v", err)
	}
	if _, err := ResolvePlaylistID(context.Background(), playlistClient, "u1", "Road Trip"); err == nil || !strings.Contains(err.Error(), "Late Night Synth") {
		t.Errorf("ResolvePlaylistID(Road Trip) err = %v, want available playlists", err)
	}

	// Empty playlist list still reports not found when /Items envelope is present.
	emptyClient := stubResolveClient{get: func(_ string, dest any) error {
		return fillJSON(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
	}}
	if _, err := ResolvePlaylistID(context.Background(), emptyClient, "u1", "Anything"); err == nil || !strings.Contains(err.Error(), "no playlist matches") {
		t.Errorf("ResolvePlaylistID on empty server err = %v", err)
	}

	// Single-object response without an Items envelope falls back to raw string.
	mockFallback := stubResolveClient{get: func(_ string, dest any) error {
		return fillJSON(map[string]any{"Id": "playlist-1", "Name": "Mock"}, dest)
	}}
	if got, err := ResolvePlaylistID(context.Background(), mockFallback, "u1", "playlist-1"); err != nil || got != "playlist-1" {
		t.Errorf("ResolvePlaylistID mock fallback = (%q, %v)", got, err)
	}

	// 32-hex IDs check GET /Items/{id}: playlists pass, non-playlists and 404s fail.
	const (
		plHex      = "40000000000000000000000000000010"
		movieHex   = "40000000000000000000000000000020"
		missingHex = "40000000000000000000000000000099"
	)
	typedIDClient := stubResolveClient{getParams: func(endpoint string, params url.Values, dest any) error {
		switch endpoint {
		case "/Items/" + plHex:
			return fillJSON(map[string]any{"Id": plHex, "Name": "Harbor Mix", "Type": "Playlist"}, dest)
		case "/Items/" + movieHex:
			return fillJSON(map[string]any{"Id": movieHex, "Name": "Copper Tide", "Type": "Movie"}, dest)
		default:
			return &APIError{StatusCode: 404, Body: "not found"}
		}
	}}
	if id, name, err := ResolvePlaylist(context.Background(), typedIDClient, "u1", plHex); err != nil || id != plHex || name != "Harbor Mix" {
		t.Errorf("ResolvePlaylist(valid hex) = (%q, %q, %v)", id, name, err)
	}
	if _, err := ResolvePlaylistID(context.Background(), typedIDClient, "u1", movieHex); err == nil || !strings.Contains(err.Error(), "Copper Tide") || !strings.Contains(err.Error(), "Movie, not a playlist") {
		t.Errorf("ResolvePlaylistID(movie hex) err = %v, want non-playlist error", err)
	}
	if _, err := ResolvePlaylistID(context.Background(), typedIDClient, "u1", missingHex); err == nil || !strings.Contains(err.Error(), "no playlist has ID") {
		t.Errorf("ResolvePlaylistID(missing hex) err = %v, want missing-playlist error", err)
	}
	err503Client := stubResolveClient{get: func(_ string, _ any) error {
		return &APIError{StatusCode: 503, Body: "unavailable"}
	}}
	if _, err := ResolvePlaylistID(context.Background(), err503Client, "u1", plHex); err == nil {
		t.Error("ResolvePlaylistID(hex) swallowed 503 APIError")
	}

	// Auth errors propagate.
	authErrClient := stubResolveClient{get: func(_ string, _ any) error {
		return &APIError{StatusCode: 500, Body: "boom"}
	}}
	if _, err := ResolveSeriesID(context.Background(), authErrClient, "u1", "Series Alpha"); err == nil {
		t.Error("ResolveSeriesID swallowed 500 APIError")
	}
	if _, err := ResolvePlaylistID(context.Background(), authErrClient, "u1", "Synth"); err == nil {
		t.Error("ResolvePlaylistID swallowed 500 APIError")
	}

	// 404/400 on playlist lookup propagates instead of returning raw playlist name as ID,
	// and cross-user playlist miss names the owning user and suggests user_id.
	err404Client := stubResolveClient{get: func(_ string, _ any) error {
		return &APIError{StatusCode: 404, Body: "not found"}
	}}
	if _, err := ResolvePlaylistID(context.Background(), err404Client, "u1", "Synth"); err == nil {
		t.Error("ResolvePlaylistID swallowed 404 APIError")
	}

	crossUserPlClient := stubResolveClient{getParams: func(endpoint string, params url.Values, dest any) error {
		switch endpoint {
		case "/Users":
			return fillJSON([]map[string]any{
				{"Id": "u1", "Name": "ReaderOne"},
				{"Id": "u2", "Name": "ReaderTwo"},
			}, dest)
		case "/Items":
			if params.Get("UserId") == "u2" {
				return fillJSON(map[string]any{
					"Items":            []map[string]any{{"Id": "pl-u2", "Name": "Autumn Mix"}},
					"TotalRecordCount": 1,
				}, dest)
			}
			return fillJSON(map[string]any{
				"Items":            []map[string]any{{"Id": "pl-u1", "Name": "Watch Later"}},
				"TotalRecordCount": 1,
			}, dest)
		}
		return nil
	}}
	if _, err := ResolvePlaylistID(context.Background(), crossUserPlClient, "u1", "Autumn Mix"); err == nil ||
		!strings.Contains(err.Error(), "ReaderOne") ||
		!strings.Contains(err.Error(), "user_id='ReaderTwo'") {
		t.Errorf("ResolvePlaylistID cross-user miss err = %v, want ReaderOne scope and user_id='ReaderTwo' hint", err)
	}
}

func TestResolveErrResult(t *testing.T) {
	res := ResolveErrResult(&APIError{StatusCode: 502, Body: "bad gateway"})
	if !res.IsError {
		t.Fatal("expected IsError=true")
	}
	userRes := ResolveErrResult(context.DeadlineExceeded)
	if !userRes.IsError {
		t.Fatal("expected IsError=true on deadline")
	}
	connErr := noResponseError{err: io.ErrUnexpectedEOF}
	connErrClient := stubResolveClient{get: func(_ string, _ any) error { return connErr }}
	if _, err := ResolveLibraryID(context.Background(), connErrClient, "Movies"); err == nil {
		t.Error("ResolveLibraryID swallowed connection error")
	}
	if _, err := ResolveUserID(context.Background(), connErrClient, "UserA"); err == nil {
		t.Error("ResolveUserID swallowed connection error")
	}
	if _, err := ResolveSeriesID(context.Background(), connErrClient, "u1", "Series Alpha"); err == nil {
		t.Error("ResolveSeriesID swallowed connection error")
	}
	connRes := ResolveErrResult(connErr)
	if !connRes.IsError || !strings.Contains(text(connRes), "Jellyfin error: connection error:") {
		t.Errorf("ResolveErrResult(noResponseError) = %q, want Jellyfin error prefix", text(connRes))
	}
	_, _, _, err := ResolveUser(context.Background(), stubResolveClient{get: func(_ string, _ any) error {
		return &APIError{StatusCode: 404}
	}}, "nobody")
	formatted := ResolveErrResult(err)
	if !formatted.IsError {
		t.Fatal("expected IsError=true")
	}

	// HTML/invalid JSON syntax errors (such as proxy error pages) propagate.
	htmlErrClient := stubResolveClient{get: func(_ string, dest any) error {
		return json.Unmarshal([]byte("<html>502</html>"), dest)
	}}
	if _, err := ResolveLibraryID(context.Background(), htmlErrClient, "Movies"); err == nil {
		t.Error("ResolveLibraryID swallowed json.SyntaxError")
	}

	// Single-object responses fall back to raw IDs when slice endpoints return no list.
	objMockClient := stubResolveClient{get: func(_ string, dest any) error {
		return fillJSON(map[string]any{"Id": "user-1", "Name": "User A"}, dest)
	}}
	if got, err := ResolveLibraryID(context.Background(), objMockClient, "lib-1"); err != nil || got != "lib-1" {
		t.Errorf("ResolveLibraryID single-object mock fallback = (%q, %v), want (\"lib-1\", nil)", got, err)
	}
	if got, err := ResolveUserID(context.Background(), objMockClient, "user-1"); err != nil || got != "user-1" {
		t.Errorf("ResolveUserID single-object mock fallback = (%q, %v), want (\"user-1\", nil)", got, err)
	}
}

func TestEffectiveUserID(t *testing.T) {
	calls := 0
	client := stubResolveClient{get: func(endpoint string, dest any) error {
		calls++
		if endpoint != "/Users" {
			t.Fatalf("unexpected endpoint %s", endpoint)
		}
		return fillJSON([]map[string]any{
			{"Id": "aaaaaaaa111111112222222233333333", "Name": "UserA"},
			{"Id": "bbbbbbbb111111112222222233333333", "Name": "UserB"},
		}, dest)
	}}

	// Empty and whitespace fall back to client.GetUserID ("u1") with zero /Users calls.
	for _, blank := range []string{"", "   "} {
		got, err := EffectiveUserID(context.Background(), client, blank)
		if err != nil || got != "u1" || calls != 0 {
			t.Fatalf("EffectiveUserID(%q) = (%q, %v), calls=%d", blank, got, err, calls)
		}
	}

	// Valid 32-hex GUID is verified against /Users, while an unknown 32-hex GUID fails.
	knownGUID := "aaaaaaaa111111112222222233333333"
	got, err := EffectiveUserID(context.Background(), client, knownGUID)
	if err != nil || got != knownGUID || calls != 1 {
		t.Fatalf("EffectiveUserID(knownGUID) = (%q, %v), calls=%d", got, err, calls)
	}
	missingGUID := "cccccccc111111112222222233333333"
	if _, err := EffectiveUserID(context.Background(), client, missingGUID); err == nil || !strings.Contains(err.Error(), "UserA") {
		t.Fatalf("EffectiveUserID(missingGUID) err = %v, want missing-user error with available users", err)
	}

	// Username resolves case-insensitively via /Users.
	calls = 0
	got, err = EffectiveUserID(context.Background(), client, "userb")
	if err != nil || got != "bbbbbbbb111111112222222233333333" || calls != 1 {
		t.Fatalf("EffectiveUserID(userb) = (%q, %v), calls=%d", got, err, calls)
	}

	// Unknown username returns an error listing available users.
	if _, err := EffectiveUserID(context.Background(), client, "unknown"); err == nil || !strings.Contains(err.Error(), "UserA") {
		t.Errorf("EffectiveUserID(unknown) err = %v", err)
	}

	// Non-admin 403 on /Users rejects usernames with an explicit permission error
	// and falls back to GET /Users/{id} for 32-hex user IDs.
	nonAdminClient := stubResolveClient{get: func(endpoint string, dest any) error {
		switch endpoint {
		case "/Users":
			return &APIError{StatusCode: 403}
		case "/Users/" + knownGUID:
			return fillJSON(map[string]any{"Id": knownGUID, "Name": "UserA"}, dest)
		case "/Users/" + missingGUID:
			return &APIError{StatusCode: 404}
		default:
			return &APIError{StatusCode: 403}
		}
	}}
	if _, err := ResolveUserID(context.Background(), nonAdminClient, "UserA"); err == nil || !strings.Contains(err.Error(), "cannot list users") {
		t.Errorf("ResolveUserID(non-admin username) err = %v, want cannot-list-users error", err)
	}
	if _, _, _, err := ResolveUser(context.Background(), nonAdminClient, "UserA"); err == nil || !strings.Contains(err.Error(), "cannot list users") {
		t.Errorf("ResolveUser(non-admin username) err = %v, want cannot-list-users error", err)
	}
	if got, err := ResolveUserID(context.Background(), nonAdminClient, knownGUID); err != nil || got != knownGUID {
		t.Errorf("ResolveUserID(non-admin own GUID) = (%q, %v), want (%q, nil)", got, err, knownGUID)
	}
	if _, err := ResolveUserID(context.Background(), nonAdminClient, missingGUID); err == nil || !strings.Contains(err.Error(), "no user has ID") {
		t.Errorf("ResolveUserID(non-admin missing GUID) err = %v, want no-user error", err)
	}
	if _, err := ResolveUserID(context.Background(), nonAdminClient, "bbbbbbbb111111112222222233333333"); err == nil || !strings.Contains(err.Error(), "cannot access user ID") {
		t.Errorf("ResolveUserID(non-admin other GUID) err = %v, want 403 access error", err)
	}
}

func TestResolveItemByTitle(t *testing.T) {
	client := stubResolveClient{getParams: func(endpoint string, params url.Values, dest any) error {
		if endpoint != "/Items" {
			t.Fatalf("unexpected endpoint %s", endpoint)
		}
		items := []map[string]any{
			{"Id": "f0000000000000000000000000000001", "Name": "Sample Film", "Type": "Folder"},
			{"Id": "b0000000000000000000000000000001", "Name": "Solo Movie", "Type": "BoxSet"},
			{"Id": "p0000000000000000000000000000001", "Name": "Solo Movie", "Type": "Playlist"},
			{"Id": "10000000000000000000000000000001", "Name": "Sample Film", "Type": "Movie", "ProductionYear": 1984},
			{"Id": "10000000000000000000000000000002", "Name": "Sample Film", "Type": "Movie", "ProductionYear": 2021},
			{"Id": "10000000000000000000000000000003", "Name": "Solo Movie", "Type": "Movie", "ProductionYear": 2016},
			{"Id": "10000000000000000000000000000004", "Name": "Shared Title", "Type": "Movie", "ProductionYear": 2015},
			{"Id": "20000000000000000000000000000004", "Name": "Shared Title", "Type": "Series", "ProductionYear": 2015},
		}
		if wantType := params.Get("IncludeItemTypes"); wantType != "" {
			var typed []map[string]any
			for _, it := range items {
				if strings.EqualFold(GetString(it, "Type"), wantType) {
					typed = append(typed, it)
				}
			}
			items = typed
		}
		return fillJSON(map[string]any{
			"Items":            items,
			"TotalRecordCount": len(items),
		}, dest)
	}}

	// BoxSet and Playlist sharing the same title do not collide with Movie.
	if got, err := ResolveItemByTitle(context.Background(), client, "u1", "solo movie"); err != nil || got != "10000000000000000000000000000003" {
		t.Errorf("ResolveItemByTitle(solo movie) = (%q, %v)", got, err)
	}
	if _, err := ResolveItemByTitle(context.Background(), client, "u1", "Sample Film"); err == nil || !strings.Contains(err.Error(), "1984") || !strings.Contains(err.Error(), "2021") {
		t.Errorf("ResolveItemByTitle(Sample Film) err = %v, want year disambiguation", err)
	}
	if got, err := ResolveItemByTitle(context.Background(), client, "u1", "Sample Film (2021)"); err != nil || got != "10000000000000000000000000000002" {
		t.Errorf("ResolveItemByTitle(Sample Film (2021)) = (%q, %v)", got, err)
	}

	// Same-title, same-year Movie + Series disambiguates by Type in the error and resolves cleanly with ResolveItemByTitleTyped.
	_, err := ResolveItemByTitle(context.Background(), client, "u1", "Shared Title (2015)")
	if err == nil || !strings.Contains(err.Error(), "Movie, 2015") || !strings.Contains(err.Error(), "Series, 2015") {
		t.Errorf("ResolveItemByTitle(Shared Title (2015)) err = %v, want Movie/Series disambiguation", err)
	}
	if got, err := ResolveItemByTitleTyped(context.Background(), client, "u1", "Shared Title (2015)", "Series"); err != nil || got != "20000000000000000000000000000004" {
		t.Errorf("ResolveItemByTitleTyped(Shared Title (2015), Series) = (%q, %v)", got, err)
	}
}

func TestVerifyParentIDAndUsernameErrorWording(t *testing.T) {
	const (
		libMovies = "11111111111111111111111111111111"
		subFolder = "22222222222222222222222222222222"
		deadBeef  = "000000000000000000000000deadbeef"
	)
	parentClient := stubResolveClient{getParams: func(endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/Library/VirtualFolders":
			return fillJSON([]map[string]any{
				{"Name": "Movies", "ItemId": libMovies},
				{"Name": "Shows", "ItemId": "33333333333333333333333333333333"},
			}, dest)
		case "/Items/" + subFolder:
			return fillJSON(map[string]any{"Id": subFolder, "Name": "Weekend Classics", "Type": "BoxSet"}, dest)
		case "/Items/" + deadBeef:
			return &APIError{StatusCode: 404}
		default:
			return &APIError{StatusCode: 404}
		}
	}}

	if id, name, err := VerifyParentID(context.Background(), parentClient, "u1", libMovies); err != nil || id != libMovies || name != "Movies" {
		t.Errorf("VerifyParentID(libMovies) = (%q, %q, %v)", id, name, err)
	}
	if id, name, err := VerifyParentID(context.Background(), parentClient, "u1", subFolder); err != nil || id != subFolder || name != "Weekend Classics" {
		t.Errorf("VerifyParentID(subFolder) = (%q, %q, %v)", id, name, err)
	}
	if _, _, err := VerifyParentID(context.Background(), parentClient, "u1", deadBeef); err == nil || !strings.Contains(err.Error(), "no library or folder has ID") || !strings.Contains(err.Error(), "Movies") {
		t.Errorf("VerifyParentID(deadBeef) err = %v, want missing library/folder error with available libraries", err)
	}

	// HTTP 404 on /Library/VirtualFolders propagates for non-ID library names.
	notFoundLibs := stubResolveClient{get: func(_ string, _ any) error {
		return &APIError{StatusCode: 404}
	}}
	if _, err := ResolveLibraryID(context.Background(), notFoundLibs, "Movies"); err == nil {
		t.Error("ResolveLibraryID swallowed 404 on /Library/VirtualFolders")
	}

	// Minimal mock returning empty VirtualFolders leaves raw ID intact.
	minimalMock := stubResolveClient{get: func(_ string, _ any) error { return nil }}
	if id, _, err := VerifyParentID(context.Background(), minimalMock, "u1", deadBeef); err != nil || id != deadBeef {
		t.Errorf("VerifyParentID minimal mock = (%q, %v), want (%q, nil)", id, err, deadBeef)
	}

	// matchUser distinguishes usernames from 32-hex IDs and lists up to 50 users without truncating at 20.
	manyUsers := make([]map[string]any, 0, 30)
	for i := range 30 {
		manyUsers = append(manyUsers, map[string]any{
			"Id":   "aaaaaaaa1111111122222222333333" + strings.Repeat("0", 2-len(strings.TrimPrefix("0", "")))[:0] + string([]byte{'0' + byte(i/10), '0' + byte(i%10)}),
			"Name": "Reader" + string([]byte{'A' + byte(i/26), 'a' + byte(i%26)}),
		})
	}
	manyClient := stubResolveClient{get: func(_ string, dest any) error {
		return fillJSON(manyUsers, dest)
	}}
	_, nameErr := ResolveUserID(context.Background(), manyClient, "Alise")
	if nameErr == nil || !strings.Contains(nameErr.Error(), "no user named 'Alise'") || strings.Contains(nameErr.Error(), "and 10 more") {
		t.Errorf("ResolveUserID(Alise, 30 users) err = %v, want 'no user named' and all 30 names listed", nameErr)
	}
	_, idErr := ResolveUserID(context.Background(), manyClient, deadBeef)
	if idErr == nil || !strings.Contains(idErr.Error(), "no user has ID '"+deadBeef+"'") {
		t.Errorf("ResolveUserID(deadBeef) err = %v, want 'no user has ID'", idErr)
	}
}

func TestResolveLibraryID_NonAdmin403UserViewsFallbackAndEmptyServerError(t *testing.T) {
	const libMovies = "11111111111111111111111111111111"

	// 1. HTTP 403 on /Library/VirtualFolders falls back to /UserViews for name and 32-hex parent resolution.
	nonAdmin := stubResolveClient{getParams: func(endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/Library/VirtualFolders":
			return &APIError{StatusCode: 403, Body: "Forbidden"}
		case "/UserViews":
			return fillJSON(map[string]any{
				"Items": []map[string]any{
					{"Id": libMovies, "Name": "Movies", "CollectionType": "movies"},
				},
			}, dest)
		default:
			return &APIError{StatusCode: 404}
		}
	}}
	if id, err := ResolveLibraryID(context.Background(), nonAdmin, "movies"); err != nil || id != libMovies {
		t.Errorf("ResolveLibraryID non-admin 403 fallback = (%q, %v), want (%q, nil)", id, err, libMovies)
	}
	if ids, names, err := ResolveLibraryIDs(context.Background(), nonAdmin, []string{"Movies"}); err != nil || !slices.Equal(ids, []string{libMovies}) || names[libMovies] != "Movies" {
		t.Errorf("ResolveLibraryIDs non-admin 403 fallback = (%v, %v, %v)", ids, names, err)
	}
	if id, name, err := VerifyParentID(context.Background(), nonAdmin, "u1", libMovies); err != nil || id != libMovies || name != "Movies" {
		t.Errorf("VerifyParentID non-admin 403 fallback = (%q, %q, %v)", id, name, err)
	}

	// 2. When /UserViews also returns 403, error propagates with admin API-key hint instead of returning raw name.
	bothForbidden := stubResolveClient{get: func(_ string, _ any) error {
		return &APIError{StatusCode: 403, Body: "Forbidden"}
	}}
	if _, err := ResolveLibraryID(context.Background(), bothForbidden, "Movies"); err == nil || !strings.Contains(err.Error(), "administrator API key") {
		t.Errorf("ResolveLibraryID both-403 err = %v, want 403 error mentioning administrator API key", err)
	}

	// 3. Explicit empty [] library list on server rejects non-ID library names instead of passing raw text through.
	emptyServer := stubResolveClient{get: func(endpoint string, dest any) error {
		if endpoint == "/Library/VirtualFolders" {
			return fillJSON([]map[string]any{}, dest)
		}
		return nil
	}}
	if _, err := ResolveLibraryID(context.Background(), emptyServer, "Movies"); err == nil || !strings.Contains(err.Error(), "no libraries are configured") {
		t.Errorf("ResolveLibraryID empty server err = %v, want no-libraries error", err)
	}
	if _, _, err := ResolveLibraryIDs(context.Background(), emptyServer, []string{"Movies"}); err == nil || !strings.Contains(err.Error(), "no libraries are configured") {
		t.Errorf("ResolveLibraryIDs empty server err = %v, want no-libraries error", err)
	}
}
