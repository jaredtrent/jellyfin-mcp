package tools_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
	"github.com/jaredtrent/jellyfin-mcp/internal/server/tools"
)

// contentPost records one PostNoContent or PostRaw call; a raw JSON body is
// recorded decoded.
type contentPost struct {
	endpoint string
	params   url.Values
	body     any
}

// recordContentPosts returns a client that appends every PostNoContent call
// and every JSON PostRaw call to posts, checking that a streamed body's size
// is its Content-Length, and records a PostRaw of any other type as a test
// failure.
func recordContentPosts(t *testing.T, posts *[]contentPost) *mockClient {
	t.Helper()
	return &mockClient{
		getFunc: subtitleAppearsAfterUpload(posts),
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			*posts = append(*posts, contentPost{endpoint, maps.Clone(params), body})
			return nil
		},
		postRawFunc: func(_ context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string) error {
			if contentType != "application/json" {
				t.Errorf("unexpected PostRaw of %s to %s", contentType, endpoint)
				return nil
			}
			b, err := io.ReadAll(body)
			if err != nil {
				t.Fatal(err)
			}
			if int64(len(b)) != size {
				t.Errorf("PostRaw to %s: body is %d bytes but size says %d", endpoint, len(b), size)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatalf("PostRaw to %s: body is not a JSON object: %v", endpoint, err)
			}
			*posts = append(*posts, contentPost{endpoint, maps.Clone(params), m})
			return nil
		},
	}
}

// contentBodyJSON returns body as the JSON object the client would send.
func contentBodyJSON(t *testing.T, body any) map[string]any {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("body is not a JSON object: %s", b)
	}
	return m
}

func TestMetadata_Apply_PostsBareRemoteSearchResult(t *testing.T) {
	var posts []contentPost
	mc := recordContentPosts(t, &posts)

	unconfirmed := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":        "apply",
		"item_id":       "item-1",
		"provider_name": "Tmdb",
		"provider_id":   "provider-id-1",
	})
	if text := resultText(t, unconfirmed); !strings.Contains(text, "confirm=true") || len(posts) != 0 {
		t.Fatalf("unconfirmed apply: want the confirmation warning and no post, got %d posts: %s", len(posts), text)
	}

	result := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":        "apply",
		"item_id":       "item-1",
		"provider_name": "Tmdb",
		"provider_id":   "provider-id-1",
		"confirm":       true,
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if len(posts) != 1 {
		t.Fatalf("got %d posts, want 1", len(posts))
	}
	post := posts[0]
	if post.endpoint != "/Items/RemoteSearch/Apply/item-1" {
		t.Errorf("endpoint = %q, want /Items/RemoteSearch/Apply/item-1", post.endpoint)
	}
	if got := post.params.Get("ReplaceAllImages"); got != "true" {
		t.Errorf("ReplaceAllImages = %q, want true", got)
	}
	body := contentBodyJSON(t, post.body)
	if _, wrapped := body["SearchResult"]; wrapped {
		t.Errorf("body wraps the search result: %v", body)
	}
	ids, ok := body["ProviderIds"].(map[string]any)
	if !ok {
		t.Fatalf("body has no top-level ProviderIds object: %v", body)
	}
	if len(ids) != 1 || ids["Tmdb"] != "provider-id-1" {
		t.Errorf("ProviderIds = %v, want {Tmdb: provider-id-1}", ids)
	}
}

// update previews with dry_run=true, asks for confirmation, and writes only
// once confirmed.
func TestMetadata_Update_DryRunThenConfirm(t *testing.T) {
	var posts []contentPost
	mc := recordContentPosts(t, &posts)
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		if endpoint == "/Users" {
			return jsonInto([]map[string]any{{"Id": "user-1", "Policy": map[string]any{"IsAdministrator": true}}}, dest)
		}
		return jsonInto(map[string]any{"Id": "item-1", "Name": "Old", "Overview": "old"}, dest)
	}
	base := map[string]any{"action": "update", "item_id": "item-1", "overview": "new"}

	dry := maps.Clone(base)
	dry["dry_run"] = true
	if text := resultText(t, callTool(t, mc, "", "jellyfin_metadata", dry)); !strings.Contains(text, "Dry run") || !strings.Contains(text, "overview") || len(posts) != 0 {
		t.Fatalf("dry run: want a preview naming overview and no post, got %d posts: %s", len(posts), text)
	}
	if text := resultText(t, callTool(t, mc, "", "jellyfin_metadata", base)); !strings.Contains(text, "confirm=true") || len(posts) != 0 {
		t.Fatalf("unconfirmed: want the confirmation warning and no post, got %d posts: %s", len(posts), text)
	}
	confirmed := maps.Clone(base)
	confirmed["confirm"] = true
	if result := callTool(t, mc, "", "jellyfin_metadata", confirmed); result.IsError || len(posts) != 1 {
		t.Fatalf("confirmed: want one post, got %d: %s", len(posts), resultText(t, result))
	}
	if body := contentBodyJSON(t, posts[0].body); body["Overview"] != "new" || posts[0].endpoint != "/Items/item-1" {
		t.Errorf("post = %s %v", posts[0].endpoint, body)
	}
	if text := resultText(t, callTool(t, mc, "", "jellyfin_metadata", map[string]any{"action": "update", "item_id": "item-1", "confirm": true})); !strings.Contains(text, "No fields to update") {
		t.Errorf("no fields: got %s", text)
	}
}

func TestMetadata_Apply_ProviderKeySpelling(t *testing.T) {
	tests := []struct {
		name, providerName, wantKey string
	}{
		{"built-in key in lower case", "tmdb", "Tmdb"},
		{"built-in key in upper case with spaces", " IMDB ", "Imdb"},
		{"compound built-in key", "musicbrainzreleasegroup", "MusicBrainzReleaseGroup"},
		{"plugin key passes through", "PluginProvider", "PluginProvider"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var posts []contentPost
			mc := recordContentPosts(t, &posts)

			result := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
				"action":        "apply",
				"item_id":       "item-1",
				"provider_name": tt.providerName,
				"provider_id":   " provider-id-1 ",
				"confirm":       true,
			})

			if result.IsError {
				t.Fatalf("unexpected error: %s", resultText(t, result))
			}
			if len(posts) != 1 {
				t.Fatalf("got %d posts, want 1", len(posts))
			}
			ids, _ := contentBodyJSON(t, posts[0].body)["ProviderIds"].(map[string]any)
			if len(ids) != 1 || ids[tt.wantKey] != "provider-id-1" {
				t.Errorf("ProviderIds = %v, want {%s: provider-id-1}", ids, tt.wantKey)
			}
		})
	}
}

func TestMetadata_Apply_RejectsBlankProvider(t *testing.T) {
	var posts []contentPost
	mc := recordContentPosts(t, &posts)

	result := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":        "apply",
		"item_id":       "item-1",
		"provider_name": "   ",
		"provider_id":   "provider-id-1",
	})

	if !result.IsError {
		t.Fatalf("expected an error, got: %s", resultText(t, result))
	}
	if len(posts) != 0 {
		t.Errorf("got %d posts, want none", len(posts))
	}
}

func TestImages_RemoteDownload_SendsQueryWithoutBody(t *testing.T) {
	tests := []struct {
		name      string
		imageType string
		wantType  string
	}{
		{"explicit type", "Backdrop", "Backdrop"},
		{"default type", "", "Primary"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var posts []contentPost
			mc := recordContentPosts(t, &posts)
			args := map[string]any{
				"action":    "remote_download",
				"item_id":   "item-1",
				"image_url": "https://images.example.com/image-1.jpg?size=original&lang=en",
			}
			if tt.imageType != "" {
				args["image_type"] = tt.imageType
			}

			result := callTool(t, mc, "", "jellyfin_images", args)

			if result.IsError {
				t.Fatalf("unexpected error: %s", resultText(t, result))
			}
			if len(posts) != 1 {
				t.Fatalf("got %d posts, want 1", len(posts))
			}
			post := posts[0]
			if post.endpoint != "/Items/item-1/RemoteImages/Download" {
				t.Errorf("endpoint = %q, want /Items/item-1/RemoteImages/Download", post.endpoint)
			}
			if got := post.params.Get("Type"); got != tt.wantType {
				t.Errorf("Type = %q, want %q", got, tt.wantType)
			}
			if got := post.params.Get("ImageUrl"); got != "https://images.example.com/image-1.jpg?size=original&lang=en" {
				t.Errorf("ImageUrl = %q", got)
			}
			if post.body != nil {
				t.Errorf("body = %v, want none", post.body)
			}
		})
	}
}

// Leading bytes of each image format the upload accepts.
var (
	contentJPEG = []byte("\xFF\xD8\xFF\xE0\x00\x10JFIF\x00\x01\x01\x00")
	contentPNG  = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0DIHDR")
	contentGIF  = []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00")
	contentWebP = []byte("RIFF\x1a\x00\x00\x00WEBPVP8L\x0d\x00\x00\x00")
	contentBMP  = []byte("BM\x3a\x00\x00\x00\x00\x00\x00\x00\x36\x00")
)

// wrapBase64 breaks s into lines and pads it with spaces, as a caller
// pasting a base64 dump might.
func wrapBase64(s string) string {
	var b strings.Builder
	b.WriteString("  ")
	for len(s) > 8 {
		b.WriteString(s[:8])
		b.WriteString("\r\n\t")
		s = s[8:]
	}
	b.WriteString(s)
	b.WriteString(" \n")
	return b.String()
}

func TestImages_Upload_PostsBase64TextWithDetectedType(t *testing.T) {
	tests := []struct {
		name            string
		image           []byte
		wantContentType string
	}{
		{"jpeg", contentJPEG, "image/jpeg"},
		{"png", contentPNG, "image/png"},
		{"gif", contentGIF, "image/gif"},
		{"webp", contentWebP, "image/webp"},
		{"bmp", contentBMP, "image/bmp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded := base64.StdEncoding.EncodeToString(tt.image)
			var gotEndpoint, gotContentType string
			var gotBody []byte
			var gotSize int64
			calls := 0
			mc := &mockClient{
				postRawFunc: func(_ context.Context, endpoint string, _ url.Values, body io.Reader, size int64, contentType string) error {
					calls++
					b, err := io.ReadAll(body)
					if err != nil {
						return err
					}
					gotEndpoint, gotBody, gotSize, gotContentType = endpoint, b, size, contentType
					return nil
				},
			}

			result := callTool(t, mc, "", "jellyfin_images", map[string]any{
				"action":     "upload",
				"item_id":    "item-1",
				"image_type": "Logo",
				"image_data": wrapBase64(encoded),
			})

			if result.IsError {
				t.Fatalf("unexpected error: %s", resultText(t, result))
			}
			if calls != 1 {
				t.Fatalf("got %d PostRaw calls, want 1", calls)
			}
			if gotEndpoint != "/Items/item-1/Images/Logo" {
				t.Errorf("endpoint = %q, want /Items/item-1/Images/Logo", gotEndpoint)
			}
			if gotContentType != tt.wantContentType {
				t.Errorf("Content-Type = %q, want %q", gotContentType, tt.wantContentType)
			}
			if string(gotBody) != encoded {
				t.Errorf("body = %q, want the base64 text %q without whitespace", gotBody, encoded)
			}
			if gotSize != int64(len(encoded)) {
				t.Errorf("size = %d, want %d", gotSize, len(encoded))
			}
		})
	}
}

func TestImages_Upload_RejectsInvalidData(t *testing.T) {
	tests := []struct {
		name      string
		imageData string
		wantError string
	}{
		{"not base64", "not base64!", "not valid base64"},
		{"data URL", "data:image/png;base64," + base64.StdEncoding.EncodeToString(contentPNG), "not valid base64"},
		{"whitespace only", " \n\t ", "not valid base64"},
		{"not an image", base64.StdEncoding.EncodeToString([]byte("plain text, not an image")), "not a JPEG, PNG, WebP, GIF, or BMP image"},
		{"corrupt past the header", base64.StdEncoding.EncodeToString(append(bytes.Clone(contentPNG), make([]byte, 2048)...))[:2000] + "!" + "AAAA", "not valid base64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mc := &mockClient{
				postRawFunc: func(_ context.Context, endpoint string, _ url.Values, _ io.Reader, _ int64, _ string) error {
					t.Errorf("unexpected PostRaw to %s", endpoint)
					return nil
				},
			}

			result := callTool(t, mc, "", "jellyfin_images", map[string]any{
				"action":     "upload",
				"item_id":    "item-1",
				"image_data": tt.imageData,
			})

			text := resultText(t, result)
			if !result.IsError {
				t.Fatalf("expected an error, got: %s", text)
			}
			if !strings.Contains(text, tt.wantError) {
				t.Errorf("error = %q, want it to mention %q", text, tt.wantError)
			}
		})
	}
}

// The largest upload the tools accept travels in one tool call and reaches
// Jellyfin in a request body Jellyfin accepts. One more byte is refused with
// the limit the schema states.
func TestUploads_SizeLimit(t *testing.T) {
	const (
		limit = 20 << 20
		// Kestrel's default request-body limit, which Jellyfin does not change.
		jellyfinMaxRequestBody = 30_000_000
	)
	// The largest call carries the upload's base64 broken into 64-character
	// lines, each CRLF escaped in JSON as four bytes, and the request around
	// it. A client whose JSON encoder escapes + as \u002B adds five bytes for
	// each +, which is one character in 64 of the base64 of an image or other
	// compressed data.
	encoded := base64.StdEncoding.EncodedLen(limit)
	lineBreaks := encoded / 64 * len(`\r\n`)
	escapedPlus := encoded / 64 * (len(`\u002B`) - 1)
	if largest := encoded + lineBreaks + escapedPlus + 64<<10; largest > jf.MaxMessageBytes {
		t.Errorf("the largest upload call is about %d bytes, over jf.MaxMessageBytes (%d)", largest, jf.MaxMessageBytes)
	}
	uploads := []struct {
		tool, action, field string
		args                map[string]any
		header              []byte
	}{
		{"jellyfin_images", "upload", "image_data", nil, contentPNG},
		{"jellyfin_subtitles_lyrics", "upload_subtitle", "subtitle_data", map[string]any{"subtitle_format": "sup"}, []byte("PG")},
	}
	for _, u := range uploads {
		t.Run(u.tool, func(t *testing.T) {
			var sent []int // sizes of the request bodies sent to Jellyfin
			var posts []contentPost
			mc := &mockClient{
				getFunc: subtitleAppearsAfterUpload(&posts),
				postRawFunc: func(_ context.Context, _ string, _ url.Values, body io.Reader, size int64, _ string) error {
					n, err := io.Copy(io.Discard, body)
					if n != size {
						t.Errorf("body is %d bytes but size says %d", n, size)
					}
					sent = append(sent, int(n))
					posts = append(posts, contentPost{})
					return err
				},
			}
			cs := newTestSession(t, mc, "")

			if got := inputDescription(t, cs, u.tool, u.field); !strings.Contains(got, "at most 20 MiB") {
				t.Errorf("%s description = %q, want it to state the 20 MiB limit", u.field, got)
			}
			for _, size := range []int{limit, limit + 1} {
				data := make([]byte, size)
				copy(data, u.header)
				args := map[string]any{"action": u.action, "item_id": "item-1", u.field: base64.StdEncoding.EncodeToString(data)}
				maps.Copy(args, u.args)
				result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: u.tool, Arguments: args})
				if err != nil {
					t.Fatalf("%d bytes: %v", size, err)
				}
				text := resultText(t, result)
				if size > limit {
					if !result.IsError || !strings.Contains(text, "exceeds the upload limit of 20 MiB") || len(sent) != 1 {
						t.Errorf("%d bytes: want the limit error and nothing sent, got %d bodies: %s", size, len(sent)-1, text)
					}
					continue
				}
				if result.IsError || len(sent) != 1 {
					t.Fatalf("%d bytes: want one upload, got %d bodies: %s", size, len(sent), text)
				}
				if sent[0] > jellyfinMaxRequestBody {
					t.Errorf("%d bytes: request body of %d bytes exceeds Jellyfin's limit of %d", size, sent[0], jellyfinMaxRequestBody)
				}
			}
		})
	}
}

// inputDescription returns the schema description of one input of a tool.
func inputDescription(t *testing.T, cs *mcp.ClientSession, tool, field string) string {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		if tl.Name != tool {
			continue
		}
		b, err := json.Marshal(tl.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Properties map[string]struct{ Description string }
		}
		if err := json.Unmarshal(b, &schema); err != nil {
			t.Fatal(err)
		}
		return schema.Properties[field].Description
	}
	t.Fatalf("no tool %s", tool)
	return ""
}

func TestSubtitles_Search_ReportsThreeLetterLanguage(t *testing.T) {
	var gotEndpoint string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			gotEndpoint = endpoint
			return jsonInto([]map[string]any{{
				"Id":                         "subtitle-1",
				"Name":                       "Test Movie subtitle",
				"ProviderName":               "Provider A",
				"Format":                     "srt",
				"ThreeLetterISOLanguageName": "eng",
				"DownloadCount":              7,
			}}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action":   "search_subtitles",
		"item_id":  "item-1",
		"language": "eng",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if gotEndpoint != "/Items/item-1/RemoteSearch/Subtitles/eng" {
		t.Errorf("endpoint = %q, want /Items/item-1/RemoteSearch/Subtitles/eng", gotEndpoint)
	}
	if !strings.Contains(text, `"language":"eng"`) {
		t.Errorf("expected language eng in result, got: %s", text)
	}
}

func TestSubtitles_Upload_SendsRequiredFlags(t *testing.T) {
	data := base64.StdEncoding.EncodeToString([]byte("1\n00:00:01,000 --> 00:00:02,000\nLine A\n"))
	tests := []struct {
		name                 string
		extraArgs            map[string]any
		wantForced, wantSDH  bool
		wantFormat, wantLang string
	}{
		{"flags unset", map[string]any{"subtitle_format": "srt"}, false, false, "srt", "eng"},
		{"flags set", map[string]any{"subtitle_format": "ass", "is_forced": true, "is_hearing_impaired": true, "subtitle_language": "spa"}, true, true, "ass", "spa"},
		{"format in upper case", map[string]any{"subtitle_format": " VTT "}, false, false, "vtt", "eng"},
		{"format with leading dot and 2-letter language fallback", map[string]any{"subtitle_format": ".srt", "language": "es"}, false, false, "srt", "spa"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var posts []contentPost
			mc := recordContentPosts(t, &posts)
			args := map[string]any{
				"action":        "upload_subtitle",
				"item_id":       "item-1",
				"subtitle_data": wrapBase64(data),
			}
			maps.Copy(args, tt.extraArgs)

			result := callTool(t, mc, "", "jellyfin_subtitles_lyrics", args)

			if result.IsError {
				t.Fatalf("unexpected error: %s", resultText(t, result))
			}
			if len(posts) != 1 {
				t.Fatalf("got %d posts, want 1", len(posts))
			}
			if posts[0].endpoint != "/Videos/item-1/Subtitles" {
				t.Errorf("endpoint = %q, want /Videos/item-1/Subtitles", posts[0].endpoint)
			}
			body := contentBodyJSON(t, posts[0].body)
			for field, want := range map[string]bool{"IsForced": tt.wantForced, "IsHearingImpaired": tt.wantSDH} {
				got, present := body[field]
				if !present {
					t.Errorf("body has no %s: %v", field, body)
				} else if got != want {
					t.Errorf("%s = %v, want %v", field, got, want)
				}
			}
			if body["Format"] != tt.wantFormat {
				t.Errorf("Format = %v, want %s", body["Format"], tt.wantFormat)
			}
			if body["Language"] != tt.wantLang {
				t.Errorf("Language = %v, want %s", body["Language"], tt.wantLang)
			}
			if body["Data"] != data {
				t.Errorf("Data = %v, want the base64 text without whitespace", body["Data"])
			}
		})
	}
}

func TestSubtitles_Upload_RejectsInvalidInput(t *testing.T) {
	valid := base64.StdEncoding.EncodeToString([]byte("WEBVTT\n"))
	tests := []struct {
		name, format, data, wantError string
	}{
		{"unsupported format", "txt", valid, "ass, mks, sami, smi, srt, ssa, sub, sup, vtt"},
		{"lrc format points to upload_lyrics", "lrc", valid, "upload_lyrics"},
		{"data URL prefix", "srt", "data:text/plain;base64," + valid, "strip any data: URL prefix"},
		{"zip archive", "srt", base64.StdEncoding.EncodeToString([]byte("PK\x03\x04archive")), "ZIP archive"},
		{"gzip archive", "srt", base64.StdEncoding.EncodeToString([]byte("\x1f\x8b\x08\x00archive")), "GZIP-compressed"},
		{"raw subtitle text", "srt", "1\n00:00:01,000 --> 00:00:02,000\nLine A\n", "not valid base64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var posts []contentPost
			mc := recordContentPosts(t, &posts)

			result := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
				"action":          "upload_subtitle",
				"item_id":         "item-1",
				"subtitle_format": tt.format,
				"subtitle_data":   tt.data,
			})

			text := resultText(t, result)
			if !result.IsError {
				t.Fatalf("expected an error, got: %s", text)
			}
			if !strings.Contains(text, tt.wantError) {
				t.Errorf("error = %q, want it to mention %q", text, tt.wantError)
			}
			if len(posts) != 0 {
				t.Errorf("got %d posts, want none", len(posts))
			}
		})
	}
}

// image_type is a path segment of the image routes, so only Jellyfin's image
// types are accepted, and nothing is sent for any other value.
func TestImages_RejectsUnknownImageType(t *testing.T) {
	for _, imageType := range []string{"../../../System/Shutdown", "primary", "Poster"} {
		requests := 0
		mc := &mockClient{
			postRawFunc:       func(context.Context, string, url.Values, io.Reader, int64, string) error { requests++; return nil },
			postNoContentFunc: func(context.Context, string, url.Values, any) error { requests++; return nil },
		}
		for _, args := range []map[string]any{
			{"action": "upload", "item_id": "item-1", "image_type": imageType, "image_data": contentPNG},
			{"action": "remote_download", "item_id": "item-1", "image_type": imageType, "image_url": "https://images.example.com/a.jpg"},
			{"action": "get_url", "item_id": "item-1", "image_type": imageType},
		} {
			result := callTool(t, mc, "", "jellyfin_images", args)
			if text := resultText(t, result); !result.IsError || (!strings.Contains(text, "is not a Jellyfin image type") && !strings.Contains(text, "does not equal any of")) {
				t.Errorf("%s with image_type %q: %s", args["action"], imageType, text)
			}
		}
		if requests != 0 {
			t.Errorf("image_type %q: %d requests were sent", imageType, requests)
		}
	}
}

func TestImages_GetURLEscapesItemID(t *testing.T) {
	mc := &mockClient{baseURLVal: "http://localhost:8096"}
	result := callTool(t, mc, "", "jellyfin_images", map[string]any{"action": "get_url", "item_id": "../System"})
	if text := resultText(t, result); !strings.Contains(text, "http://localhost:8096/Items/..%2FSystem/Images/Primary/0") {
		t.Errorf("got %s", text)
	}
}

func TestImages_ListGetURLRemoteListAndRemoteDownloadValidation(t *testing.T) {
	imagesFixture := []map[string]any{
		{
			"ImageType": "Primary",
			"ImageTag":  "tag-primary-1",
			"Path":      "/config/metadata/poster.jpg",
			"BlurHash":  "LEHV6nWB2yk8pyo0adR*.7kCMdnj",
			"Width":     2000,
			"Height":    3000,
			"Size":      1_301_687,
		},
		{
			"ImageType":  "Backdrop",
			"ImageIndex": 0,
			"ImageTag":   "tag-backdrop-0",
			"Path":       "/config/metadata/backdrop.jpg",
			"Width":      3840,
			"Height":     2160,
			"Size":       2_500_000,
		},
	}

	mc := &mockClient{
		baseURLVal: "https://user:secret@media.example.com:8096/",
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Items/movie-1/Images":
				return jsonInto(imagesFixture, dest)
			case "/Items/movie-1/RemoteImages":
				if params.Get("ProviderName") == "fanart.tv" || params.Get("ProviderName") == "FanArt" {
					return jsonInto(map[string]any{
						"Images":           []map[string]any{},
						"TotalRecordCount": 0,
						"Providers":        []string{"TheMovieDb"},
					}, dest)
				}
				return jsonInto(map[string]any{
					"Images": []map[string]any{
						{
							"Url":             "https://images.example.com/logo.png",
							"ThumbnailUrl":    "https://images.example.com/logo-thumb.png",
							"ProviderName":    "TheMovieDb",
							"Type":            "Logo",
							"Width":           800,
							"Height":          310,
							"CommunityRating": 8.5,
							"VoteCount":       12,
							"RatingType":      "Score",
							"Language":        "en",
						},
					},
					"TotalRecordCount": 1,
					"Providers":        []string{"TheMovieDb"},
				}, dest)
			default:
				return &jf.APIError{StatusCode: 404, Body: "Not Found"}
			}
		},
	}

	t.Run("list projects size, server_file_path, image_tag, blur_hash, nullable image_index, and image_type filter", func(t *testing.T) {
		allRes := callTool(t, mc, "", "jellyfin_images", map[string]any{"action": "list", "item_id": "movie-1"})
		allText := resultText(t, allRes)
		if allRes.IsError {
			t.Fatal(allText)
		}
		for _, want := range []string{
			`"slot":"Primary (index 0)"`,
			`"slot":"Backdrop (index 0)"`,
			`"slot_index":0`,
			`"image_index":0`,
			`"size":1301687`,
			`"server_file_path":"/config/metadata/poster.jpg"`,
			`"image_tag":"tag-primary-1"`,
			`"blur_hash":"LEHV6nWB2yk8pyo0adR*.7kCMdnj"`,
		} {
			if !strings.Contains(allText, want) {
				t.Errorf("list missing %q: %s", want, allText)
			}
		}
		if strings.Contains(allText, `"image_index":null`) {
			t.Errorf("single-slot image should omit null image_index: %s", allText)
		}

		filteredRes := callTool(t, mc, "", "jellyfin_images", map[string]any{"action": "list", "item_id": "movie-1", "image_type": "Backdrop"})
		filteredText := resultText(t, filteredRes)
		if filteredRes.IsError || !strings.Contains(filteredText, "1 of 2 total, filtered by image_type=Backdrop") || strings.Contains(filteredText, "poster.jpg") {
			t.Errorf("filtered list = %s (isError=%v)", filteredText, filteredRes.IsError)
		}
	})

	t.Run("get_url checks slot existence, strips userinfo and trailing slash, appends tag, and rejects negative index", func(t *testing.T) {
		okRes := callTool(t, mc, "", "jellyfin_images", map[string]any{"action": "get_url", "item_id": "movie-1", "image_type": "Primary"})
		okText := resultText(t, okRes)
		if okRes.IsError {
			t.Fatal(okText)
		}
		if strings.Contains(okText, "secret") || !strings.Contains(okText, "https://media.example.com:8096/Items/movie-1/Images/Primary/0?tag=tag-primary-1") {
			t.Errorf("unexpected get_url output: %s", okText)
		}

		missingRes := callTool(t, mc, "", "jellyfin_images", map[string]any{"action": "get_url", "item_id": "movie-1", "image_type": "Disc"})
		missingText := resultText(t, missingRes)
		if !missingRes.IsError || !strings.Contains(missingText, "no Disc image at index 0") || !strings.Contains(missingText, "Primary[0], Backdrop[0]") {
			t.Errorf("expected missing Disc slot error, got (isError=%v): %s", missingRes.IsError, missingText)
		}

		negRes := callTool(t, mc, "", "jellyfin_images", map[string]any{"action": "get_url", "item_id": "movie-1", "image_index": -1})
		if negText := resultText(t, negRes); !negRes.IsError || (!strings.Contains(negText, "0 or greater") && !strings.Contains(negText, "less than 0")) {
			t.Errorf("expected negative index error, got: %s", negText)
		}
	})

	t.Run("remote_list includes providers, total_record_count, thumbnail_url, and provider mismatch note", func(t *testing.T) {
		mismatchRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":        "remote_list",
			"item_id":       "movie-1",
			"image_type":    "Logo",
			"provider_name": "fanart.tv",
		})
		mismatchText := resultText(t, mismatchRes)
		if mismatchRes.IsError || !strings.Contains(mismatchText, `"providers":["TheMovieDb"]`) || !strings.Contains(mismatchText, "not among this item's enabled remote image providers") {
			t.Errorf("unexpected mismatch remote_list output (isError=%v): %s", mismatchRes.IsError, mismatchText)
		}

		okRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":     "remote_list",
			"item_id":    "movie-1",
			"image_type": "Logo",
		})
		okText := resultText(t, okRes)
		if okRes.IsError || !strings.Contains(okText, `"total_record_count":1`) || !strings.Contains(okText, `"thumbnail_url":"https://images.example.com/logo-thumb.png"`) {
			t.Errorf("unexpected remote_list output: %s", okText)
		}
	})

	t.Run("remote_download rejects non-http, localhost, and loopback URLs and item_id is checked before image_type", func(t *testing.T) {
		for _, badURL := range []string{"file:///etc/passwd", "http://127.0.0.1:8080/a.jpg", "http://169.254.169.254/latest", "http://localhost/a.jpg"} {
			res := callTool(t, mc, "", "jellyfin_images", map[string]any{
				"action":    "remote_download",
				"item_id":   "movie-1",
				"image_url": badURL,
			})
			if !res.IsError {
				t.Errorf("expected error for image_url %q, got: %s", badURL, resultText(t, res))
			}
		}
		emptyItemRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":     "list",
			"item_id":    "   ",
			"image_type": "Primary",
		})
		if !emptyItemRes.IsError || !strings.Contains(resultText(t, emptyItemRes), "item_id is required") {
			t.Errorf("expected item_id check, got: %s", resultText(t, emptyItemRes))
		}
	})
}

func TestImages_RenderPreviewProvidersPagingReorderDeleteAndIndexedUpload(t *testing.T) {
	pngB64 := base64.StdEncoding.EncodeToString(contentPNG)
	imagesFixture := []map[string]any{
		{"ImageType": "Primary", "ImageTag": "tag-p", "Width": 1000, "Height": 1500},
		{"ImageType": "Backdrop", "ImageIndex": 0, "ImageTag": "tag-b0", "Width": 3840, "Height": 2160},
		{"ImageType": "Backdrop", "ImageIndex": 1, "ImageTag": "tag-b1", "Width": 1920, "Height": 1080},
	}

	var (
		lastGetEndpoint  string
		lastGetParams    url.Values
		lastDoEndpoint   string
		lastDoParams     url.Values
		lastPostEndpoint string
		lastPostParams   url.Values
		lastRawEndpoint  string
		lastDelEndpoint  string
	)
	mc := &mockClient{
		baseURLVal: "http://jellyfin.example.com:8096",
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			lastGetEndpoint = endpoint
			lastGetParams = maps.Clone(params)
			switch endpoint {
			case "/Items/movie-1/Images":
				return jsonInto(imagesFixture, dest)
			case "/Items/movie-1/RemoteImages/Providers":
				return jsonInto([]map[string]any{
					{"Name": "TheMovieDb", "SupportedImages": []string{"Primary", "Backdrop", "Logo"}},
					{"Name": "FanArt", "SupportedImages": []string{"Art", "Disc", "Logo"}},
				}, dest)
			case "/Items/movie-1/RemoteImages":
				return jsonInto(map[string]any{
					"Images": []map[string]any{
						{"Url": "https://images.example.com/1.jpg", "ThumbnailUrl": "https://images.example.com/1-t.jpg", "ProviderName": "TheMovieDb", "Type": "Primary", "Language": "ko", "Width": 2000, "Height": 3000},
						{"Url": "https://images.example.com/2.jpg", "ThumbnailUrl": "https://images.example.com/2-t.jpg", "ProviderName": "TheMovieDb", "Type": "Primary", "Language": "", "Width": 2000, "Height": 3000},
					},
					"TotalRecordCount": 14,
					"Providers":        []string{"TheMovieDb", "FanArt"},
				}, dest)
			default:
				return &jf.APIError{StatusCode: 404, Body: "Not Found"}
			}
		},
		doRequestFunc: func(_ context.Context, method, endpoint string, params url.Values, _ any) ([]byte, error) {
			if method == "GET" {
				lastDoEndpoint = endpoint
				lastDoParams = maps.Clone(params)
				return contentPNG, nil
			}
			return nil, nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, _ any) error {
			lastPostEndpoint = endpoint
			lastPostParams = maps.Clone(params)
			return nil
		},
		postRawFunc: func(_ context.Context, endpoint string, _ url.Values, _ io.Reader, _ int64, _ string) error {
			lastRawEndpoint = endpoint
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			lastDelEndpoint = endpoint
			return nil
		},
	}

	t.Run("get_url supports render parameters and rejects mismatched tag override", func(t *testing.T) {
		badTag := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":      "get_url",
			"item_id":     "movie-1",
			"image_type":  "Backdrop",
			"image_index": 1,
			"tag":         "cache-tagged",
		})
		if !badTag.IsError || !strings.Contains(resultText(t, badTag), "tag-b1") {
			t.Errorf("expected mismatched tag rejection naming real ImageTag, got: %s", resultText(t, badTag))
		}

		res := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":      "get_url",
			"item_id":     "movie-1",
			"image_type":  "Backdrop",
			"image_index": 1,
			"max_width":   400,
			"max_height":  225,
			"quality":     85,
			"format":      "Webp",
			"tag":         "tag-b1",
		})
		txt := resultText(t, res)
		if res.IsError {
			t.Fatal(txt)
		}
		for _, want := range []string{"/Items/movie-1/Images/Backdrop/1?", "format=Webp", "maxHeight=225", "maxWidth=400", "quality=85", "tag=tag-b1"} {
			if !strings.Contains(txt, want) {
				t.Errorf("missing %q in get_url output: %s", want, txt)
			}
		}
	})

	t.Run("get_image returns bounded MCP ImageContent and rejects Svg", func(t *testing.T) {
		svgRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":  "get_image",
			"item_id": "movie-1",
			"format":  "Svg",
		})
		if !svgRes.IsError || !strings.Contains(resultText(t, svgRes), "Svg") {
			t.Errorf("expected Svg rejection on get_image, got: %s", resultText(t, svgRes))
		}

		res := callTool(t, mc, "find-media", "jellyfin_images", map[string]any{
			"action":      "get_image",
			"item_id":     "movie-1",
			"image_type":  "Backdrop",
			"image_index": 1,
		})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		if lastDoEndpoint != "/Items/movie-1/Images/Backdrop/1" || lastDoParams.Get("maxWidth") != "512" || lastDoParams.Get("tag") != "tag-b1" {
			t.Errorf("unexpected get_image call: endpoint=%s params=%v", lastDoEndpoint, lastDoParams)
		}
		hasImg := false
		for _, c := range res.Content {
			if ic, ok := c.(*mcp.ImageContent); ok && len(ic.Data) > 0 && ic.MIMEType == "image/png" {
				hasImg = true
			}
		}
		if !hasImg {
			t.Errorf("expected ImageContent in get_image response, got %+v", res.Content)
		}
	})

	t.Run("remote_providers and remote_list paging/all-languages work in read-only projection", func(t *testing.T) {
		provRes := callTool(t, mc, "find-media", "jellyfin_images", map[string]any{
			"action":  "remote_providers",
			"item_id": "movie-1",
		})
		provTxt := resultText(t, provRes)
		if provRes.IsError || !strings.Contains(provTxt, "TheMovieDb") || !strings.Contains(provTxt, "FanArt") {
			t.Errorf("unexpected remote_providers: %s", provTxt)
		}

		rlRes := callTool(t, mc, "find-media", "jellyfin_images", map[string]any{
			"action":                "remote_list",
			"item_id":               "movie-1",
			"include_all_languages": true,
			"start_index":           2,
			"limit":                 2,
		})
		rlTxt := resultText(t, rlRes)
		if rlRes.IsError {
			t.Fatal(rlTxt)
		}
		if lastGetEndpoint != "/Items/movie-1/RemoteImages" || lastGetParams.Get("IncludeAllLanguages") != "true" || lastGetParams.Get("StartIndex") != "2" || lastGetParams.Get("Limit") != "2" || lastGetParams.Get("Type") != "" {
			t.Errorf("unexpected remote_list query: endpoint=%s params=%v", lastGetEndpoint, lastGetParams)
		}
		if !strings.Contains(rlTxt, `"next_start_index":4`) || !strings.Contains(rlTxt, `"ko":1`) {
			t.Errorf("missing paging or language counts in remote_list: %s", rlTxt)
		}
	})

	t.Run("reorder moves multi-slot backdrop and rejects single-slot Primary", func(t *testing.T) {
		badRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":      "reorder",
			"item_id":     "movie-1",
			"image_type":  "Primary",
			"image_index": 0,
			"new_index":   1,
		})
		if !badRes.IsError || !strings.Contains(resultText(t, badRes), "Backdrop or Screenshot") {
			t.Errorf("expected single-slot reorder error, got: %s", resultText(t, badRes))
		}

		okRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":      "reorder",
			"item_id":     "movie-1",
			"image_index": 1,
			"new_index":   0,
		})
		if okRes.IsError {
			t.Fatal(resultText(t, okRes))
		}
		if lastPostEndpoint != "/Items/movie-1/Images/Backdrop/1/Index" || lastPostParams.Get("newIndex") != "0" {
			t.Errorf("unexpected reorder request: endpoint=%s params=%v", lastPostEndpoint, lastPostParams)
		}
	})

	t.Run("delete previews then deletes, and indexed upload targets slot index", func(t *testing.T) {
		cs := newTestSession(t, mc, "")
		prevRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "jellyfin_images",
			Arguments: map[string]any{"action": "delete", "item_id": "movie-1", "image_type": "Backdrop", "image_index": 1},
		})
		if err != nil {
			t.Fatal(err)
		}
		if prevRes.IsError || !strings.Contains(resultText(t, prevRes), "CONFIRMATION REQUIRED") || lastDelEndpoint != "" {
			t.Fatalf("expected confirmation gate without delete, got: %s (del=%q)", resultText(t, prevRes), lastDelEndpoint)
		}
		confirmRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "jellyfin_images",
			Arguments: map[string]any{"action": "delete", "item_id": "movie-1", "image_type": "Backdrop", "image_index": 1, "confirm": true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if confirmRes.IsError || lastDelEndpoint != "/Items/movie-1/Images/Backdrop/1" || !strings.Contains(resultText(t, confirmRes), "1 Backdrop image remaining") {
			t.Errorf("unexpected confirmed delete: %s (del=%q)", resultText(t, confirmRes), lastDelEndpoint)
		}

		upRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":      "upload",
			"item_id":     "movie-1",
			"image_type":  "Backdrop",
			"image_index": 1,
			"image_data":  pngB64,
		})
		if upRes.IsError || lastRawEndpoint != "/Items/movie-1/Images/Backdrop/1" || !strings.Contains(resultText(t, upRes), "replacing the previous Backdrop[1]") {
			t.Errorf("unexpected indexed upload: %s (endpoint=%q)", resultText(t, upRes), lastRawEndpoint)
		}

		ddMC := *mc
		ddMC.disableDestructive = true
		lastRawEndpoint = ""
		ddUp := callTool(t, &ddMC, "", "jellyfin_images", map[string]any{
			"action":      "upload",
			"item_id":     "movie-1",
			"image_type":  "Backdrop",
			"image_index": 1,
			"image_data":  pngB64,
		})
		if !ddUp.IsError || !strings.Contains(resultText(t, ddUp), "--disable-destructive") || lastRawEndpoint != "" {
			t.Errorf("expected --disable-destructive refusal on occupied indexed upload, got: %s", resultText(t, ddUp))
		}
	})

	t.Run("rejects title item_id pre-upload with connection-aware hint and echoes item_id and slot_index on writes", func(t *testing.T) {
		lastRawEndpoint = ""
		titleAll := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":     "upload",
			"item_id":    "Night Ferry",
			"image_data": pngB64,
		})
		if !titleAll.IsError || lastRawEndpoint != "" || !strings.Contains(resultText(t, titleAll), "jellyfin_search") {
			t.Errorf("expected pre-upload title rejection naming jellyfin_search, got: %s (raw=%q)", resultText(t, titleAll), lastRawEndpoint)
		}
		titleManageOnly := callTool(t, mc, "manage-media", "jellyfin_images", map[string]any{
			"action":     "upload",
			"item_id":    "Night Ferry",
			"image_data": pngB64,
		})
		if !titleManageOnly.IsError || strings.Contains(resultText(t, titleManageOnly), "jellyfin_search") {
			t.Errorf("expected manage-media standalone hint to omit unloaded jellyfin_search, got: %s", resultText(t, titleManageOnly))
		}

		dlRes := callTool(t, mc, "", "jellyfin_images", map[string]any{
			"action":     "remote_download",
			"item_id":    "movie-1",
			"image_type": "Backdrop",
			"image_url":  "https://images.example.com/backdrop.jpg",
		})
		if dlRes.IsError {
			t.Fatalf("unexpected remote_download error: %s", resultText(t, dlRes))
		}
		dlOut := structured[jf.ImagesOutput](t, dlRes)
		if dlOut.ItemID != "movie-1" || dlOut.SlotIndex == nil || *dlOut.SlotIndex != 2 {
			t.Errorf("expected remote_download ImagesOutput with item_id='movie-1' and slot_index=2, got: %+v", dlOut)
		}
	})
}

// subtitleAppearsAfterUpload answers an item read with one external subtitle
// track once a post has been recorded, and with none before, the way the
// server lists an uploaded track after it re-probes the item.
func subtitleAppearsAfterUpload(posts *[]contentPost) func(context.Context, string, url.Values, any) error {
	return func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		if !strings.HasPrefix(endpoint, "/Items/") {
			return nil
		}
		streams := []any{}
		if len(*posts) > 0 {
			streams = append(streams, map[string]any{"Type": "Subtitle", "IsExternal": true, "Index": 0})
		}
		if m, ok := dest.(*map[string]any); ok {
			*m = map[string]any{"Id": "item-1", "Name": "Item One", "MediaStreams": streams}
		}
		return nil
	}
}

func TestContent_ConfirmationPromptsAndSubtitleTrackValidation(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Items":
				return jsonInto(map[string]any{"Items": []map[string]any{
					{"Id": "v1", "Name": "Test Movie", "MediaStreams": []any{map[string]any{"Type": "Video", "DisplayTitle": "4K HEVC"}}},
					{"Id": "v2", "Name": "Test Movie", "MediaStreams": []any{map[string]any{"Type": "Video", "Width": float64(1920), "Height": float64(1080)}}},
				}}, dest)
			case "/Items/movie-1":
				return jsonInto(map[string]any{
					"Id":   "movie-1",
					"Name": "Sample Movie",
					"MediaStreams": []any{
						map[string]any{"Index": float64(2), "Type": "Subtitle", "IsExternal": false, "Language": "eng", "Codec": "subrip"},
						map[string]any{"Index": float64(3), "Type": "Subtitle", "IsExternal": true, "Language": "eng", "Codec": "srt"},
					},
				}, dest)
			}
			return nil
		},
	}

	mergeRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":   "merge_versions",
		"item_ids": []any{"v1", "v2"},
	})
	mergeText := resultText(t, mergeRes)
	for _, want := range []string{"'Test Movie [4K HEVC]'", "'Test Movie [1920x1080]'", "highest-resolution version as primary"} {
		if !strings.Contains(mergeText, want) {
			t.Errorf("merge_versions prompt missing %q: %s", want, mergeText)
		}
	}

	metaRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":  "update",
		"item_id": "movie-1",
		"genres":  []any{"Sci-Fi", "Drama"},
		"tags":    []any{"4k"},
	})
	metaText := resultText(t, metaRes)
	for _, want := range []string{"Update metadata of 'Sample Movie'?", `genres=["Sci-Fi", "Drama"]`, `tags=["4k"]`, "Replacing genres, tags overwrites existing values in those lists."} {
		if !strings.Contains(metaText, want) {
			t.Errorf("metadata update prompt missing %q: %s", want, metaText)
		}
	}

	batchMeta := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":   "batch_update",
		"item_ids": []any{"v1", "v2"},
		"tags":     []any{"classic"},
		"dry_run":  false,
	})
	if text := resultText(t, batchMeta); !strings.Contains(text, "Update metadata of 2 items") || !strings.Contains(text, "'Test Movie'") {
		t.Errorf("batch_update prompt = %s", text)
	}

	embeddedSub := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "delete_subtitle", "item_id": "movie-1", "subtitle_index": 2,
	})
	if !embeddedSub.IsError || !strings.Contains(resultText(t, embeddedSub), "embedded inside the media file and cannot be deleted") {
		t.Errorf("expected embedded track refusal, got: %s", resultText(t, embeddedSub))
	}

	missingSub := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "delete_subtitle", "item_id": "movie-1", "subtitle_index": 9,
	})
	if !missingSub.IsError || !strings.Contains(resultText(t, missingSub), "has no subtitle track at index 9") {
		t.Errorf("expected missing track refusal, got: %s", resultText(t, missingSub))
	}

	extSub := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "delete_subtitle", "item_id": "movie-1", "subtitle_index": 3,
	})
	if text := resultText(t, extSub); !strings.Contains(text, "Delete external subtitle track 3 (eng, srt) from 'Sample Movie'?") {
		t.Errorf("external track prompt = %s", text)
	}

	batchSubs := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "batch_download_subtitles", "item_ids": []any{"v1", "v2"}, "language": "spa",
	})
	if text := resultText(t, batchSubs); !strings.Contains(text, "Search for and download 'spa' subtitles for 2 items ('Test Movie', 'Test Movie')?") {
		t.Errorf("batch_download_subtitles prompt = %s", text)
	}
}

func TestVideos_SplitVersions_PreGateChecks(t *testing.T) {
	var deleted []string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Items/folder-grouped":
				return jsonInto(map[string]any{
					"Id":               "folder-grouped",
					"Name":             "Sample Movie",
					"MediaSourceCount": float64(2),
					"MediaSources": []any{
						map[string]any{"Id": "s1", "Type": "Default"},
						map[string]any{"Id": "s2", "Type": "Default"},
					},
				}, dest)
			case "/Items/single-version":
				return jsonInto(map[string]any{
					"Id":               "single-version",
					"Name":             "Single Movie",
					"MediaSourceCount": float64(1),
					"MediaSources": []any{
						map[string]any{"Id": "s3", "Type": "Default"},
					},
				}, dest)
			case "/Items/merged-item":
				return jsonInto(map[string]any{
					"Id":               "merged-item",
					"Name":             "Test Movie",
					"MediaSourceCount": float64(2),
					"MediaSources": []any{
						map[string]any{"Id": "v1", "Type": "Default"},
						map[string]any{"Id": "v2", "Type": "Grouping"},
					},
				}, dest)
			case "/Items/missing-item":
				return &jf.APIError{StatusCode: 404}
			}
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			deleted = append(deleted, endpoint)
			return nil
		},
	}

	folderRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{"action": "split_versions", "item_id": "folder-grouped"})
	if !folderRes.IsError || !strings.Contains(resultText(t, folderRes), "folder-grouped versions in the same directory") {
		t.Errorf("expected folder-grouped refusal before gating, got: %s", resultText(t, folderRes))
	}

	singleRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{"action": "split_versions", "item_id": "single-version"})
	if !singleRes.IsError || !strings.Contains(resultText(t, singleRes), "has no merged alternate versions to split") {
		t.Errorf("expected single-version refusal before gating, got: %s", resultText(t, singleRes))
	}

	missingRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{"action": "split_versions", "item_id": "missing-item"})
	if !missingRes.IsError || !strings.Contains(resultText(t, missingRes), "was not found") {
		t.Errorf("expected 404 refusal before gating, got: %s", resultText(t, missingRes))
	}

	promptRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{"action": "split_versions", "item_id": "merged-item"})
	if promptRes.IsError || !strings.Contains(resultText(t, promptRes), "Split the alternate versions of 'Test Movie' back into separate items?") {
		t.Errorf("merged item prompt = %s", resultText(t, promptRes))
	}
	if len(deleted) != 0 {
		t.Fatalf("deleted before confirmation: %v", deleted)
	}

	applyRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{"action": "split_versions", "item_id": "merged-item", "confirm": true})
	if applyRes.IsError || len(deleted) != 1 || deleted[0] != "/Videos/merged-item/AlternateSources" {
		t.Errorf("confirmed split = %s, deleted = %v", resultText(t, applyRes), deleted)
	}
}

func TestSubtitlesLyrics_PreGateValidationAndConfirmedDeletes(t *testing.T) {
	var deleted []string
	var searches []string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Items":
				ids := params.Get("Ids")
				if strings.Contains(ids, "audio-ext") {
					return jsonInto(map[string]any{"Items": []map[string]any{
						{"Id": "audio-ext", "Name": "Sample Song", "Type": "Audio", "MediaStreams": []any{}},
					}}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{}}, dest)
			case "/Items/movie-subs":
				return jsonInto(map[string]any{
					"Id":   "movie-subs",
					"Name": "Sample Movie",
					"Type": "Movie",
					"Path": "/media/movies/Sample Movie (2020)/Sample Movie (2020).mkv",
					"MediaStreams": []any{
						map[string]any{"Index": float64(0), "Type": "Subtitle", "IsExternal": true, "Language": "eng", "Codec": "subrip", "Path": "/media/movies/Sample Movie (2020)/Sample Movie (2020).en.srt"},
						map[string]any{"Index": float64(1), "Type": "Subtitle", "IsExternal": true, "Language": "spa", "Codec": "subrip", "Path": "/media/movies/Sample Movie (2020)/Sample Movie (2020).es.srt"},
					},
				}, dest)
			case "/Items/movie-empty":
				return jsonInto(map[string]any{
					"Id":           "movie-empty",
					"Name":         "Silent Reel",
					"Type":         "Movie",
					"MediaStreams": []any{},
				}, dest)
			case "/Items/audio-none":
				return jsonInto(map[string]any{
					"Id":           "audio-none",
					"Name":         "Instrumental Track",
					"AlbumArtist":  "Sample Ensemble",
					"Type":         "Audio",
					"Path":         "/media/music/01 - Instrumental Track.flac",
					"HasLyrics":    false,
					"MediaStreams": []any{map[string]any{"Index": float64(0), "Type": "Audio"}},
				}, dest)
			case "/Items/audio-embedded":
				return jsonInto(map[string]any{
					"Id":          "audio-embedded",
					"Name":        "Tagged Track",
					"AlbumArtist": "Sample Ensemble",
					"Type":        "Audio",
					"Path":        "/media/music/02 - Tagged Track.flac",
					"HasLyrics":   true,
					"MediaStreams": []any{
						map[string]any{"Index": float64(0), "Type": "Audio"},
						map[string]any{"Index": float64(1), "Type": "Lyric", "IsExternal": false, "Path": "/media/music/02 - Tagged Track.flac"},
					},
				}, dest)
			case "/Items/audio-ext":
				return jsonInto(map[string]any{
					"Id":          "audio-ext",
					"Name":        "Synced Track",
					"AlbumArtist": "Sample Artist",
					"Type":        "Audio",
					"Path":        "/media/music/03 - Synced Track.flac",
					"HasLyrics":   true,
					"MediaStreams": []any{
						map[string]any{"Index": float64(0), "Type": "Audio"},
						// Jellyfin 12 reports external .lrc sidecar files with IsExternal=false and a distinct .lrc Path.
						map[string]any{"Index": float64(1), "Type": "Lyric", "IsExternal": false, "Path": "/media/music/03 - Synced Track.lrc"},
					},
				}, dest)
			case "/Items/forbidden-item":
				return &jf.APIError{StatusCode: 403}
			case "/Items/not-a-hex-id":
				return &jf.APIError{StatusCode: 400}
			}
			if strings.Contains(endpoint, "/RemoteSearch/Subtitles/") {
				searches = append(searches, endpoint)
			}
			return &jf.APIError{StatusCode: 404}
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			deleted = append(deleted, endpoint)
			return nil
		},
	}

	// Negative subtitle_index is rejected upfront without calling Jellyfin or showing CONFIRMATION REQUIRED.
	negRes := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "delete_subtitle", "item_id": "movie-subs", "subtitle_index": -1,
	})
	if !negRes.IsError || strings.Contains(resultText(t, negRes), "CONFIRMATION REQUIRED") {
		t.Fatalf("expected error on negative subtitle_index, got: %s", resultText(t, negRes))
	}

	// Non-hex 400, 403 API error, non-video item, and empty MediaStreams: [] all fail pre-gate on delete_subtitle.
	for _, tc := range []struct {
		name string
		item string
		want string
	}{
		{"bad request slug", "not-a-hex-id", "not a valid Jellyfin item ID"},
		{"forbidden lookup", "forbidden-item", "Jellyfin API error"},
		{"non-video audio item", "audio-ext", "not a video item"},
		{"zero streams item", "movie-empty", "has no subtitle track at index 0"},
	} {
		t.Run("delete_subtitle_"+tc.name, func(t *testing.T) {
			res := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
				"action": "delete_subtitle", "item_id": tc.item, "subtitle_index": 0,
			})
			txt := resultText(t, res)
			if !res.IsError || strings.Contains(txt, "CONFIRMATION REQUIRED") || !strings.Contains(txt, tc.want) {
				t.Errorf("got IsError=%v text=%q, want error containing %q", res.IsError, txt, tc.want)
			}
		})
	}

	// Trimmed item_id previews external subtitle file and deletes on confirm=true, echoing remaining tracks.
	subPreview := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "delete_subtitle", "item_id": "  movie-subs  ", "subtitle_index": 1,
	})
	subPreviewText := resultText(t, subPreview)
	for _, want := range []string{"CONFIRMATION REQUIRED", "Delete external subtitle track 1 (spa, subrip) from 'Sample Movie'?", "Sample Movie (2020).es.srt"} {
		if !strings.Contains(subPreviewText, want) {
			t.Errorf("subtitle delete preview missing %q: %s", want, subPreviewText)
		}
	}
	subConfirm := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "delete_subtitle", "item_id": "  movie-subs  ", "subtitle_index": 1, "confirm": true,
	})
	subConfirmText := resultText(t, subConfirm)
	if subConfirm.IsError || len(deleted) != 1 || deleted[0] != "/Videos/movie-subs/Subtitles/1" {
		t.Fatalf("confirmed subtitle delete = %s, deleted = %v", subConfirmText, deleted)
	}
	for _, want := range []string{"Deleted external subtitle track 1", "Sample Movie", "Sample Movie (2020).en.srt"} {
		if !strings.Contains(subConfirmText, want) {
			t.Errorf("subtitle delete result missing %q: %s", want, subConfirmText)
		}
	}

	// delete_lyrics rejects lyricless, embedded-only, and non-Audio items pre-gate.
	for _, tc := range []struct {
		name string
		item string
		want string
	}{
		{"no saved lyrics", "audio-none", "has no saved external lyrics to delete"},
		{"embedded lyrics", "audio-embedded", "embedded inside the audio file"},
		{"non-audio movie", "movie-subs", "not an Audio track"},
	} {
		t.Run("delete_lyrics_"+tc.name, func(t *testing.T) {
			res := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
				"action": "delete_lyrics", "item_id": tc.item,
			})
			txt := resultText(t, res)
			if !res.IsError || strings.Contains(txt, "CONFIRMATION REQUIRED") || !strings.Contains(txt, tc.want) {
				t.Errorf("got IsError=%v text=%q, want error containing %q", res.IsError, txt, tc.want)
			}
		})
	}

	// delete_lyrics previews Jellyfin 12 external .lrc sidecar (naming artist, ID, and file) and deletes on confirm=true.
	lyricPreview := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "delete_lyrics", "item_id": "audio-ext",
	})
	lyricPreviewText := resultText(t, lyricPreview)
	for _, want := range []string{"CONFIRMATION REQUIRED", "03 - Synced Track.lrc", "'Synced Track' by Sample Artist", "audio-ext", "embedded in the audio file are not touched"} {
		if !strings.Contains(lyricPreviewText, want) {
			t.Errorf("lyric delete preview missing %q: %s", want, lyricPreviewText)
		}
	}
	lyricConfirm := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
		"action": "delete_lyrics", "item_id": "audio-ext", "confirm": true,
	})
	if lyricConfirm.IsError || len(deleted) != 2 || deleted[1] != "/Audio/audio-ext/Lyrics" {
		t.Fatalf("confirmed lyric delete = %s, deleted = %v", resultText(t, lyricConfirm), deleted)
	}

	// batch_download_subtitles rejects non-video Audio items before confirmation and even when confirm=true is sent directly.
	for _, confirm := range []any{nil, true} {
		args := map[string]any{"action": "batch_download_subtitles", "item_ids": []any{"audio-ext"}}
		if confirm != nil {
			args["confirm"] = confirm
		}
		batchRes := callTool(t, mc, "", "jellyfin_subtitles_lyrics", args)
		batchText := resultText(t, batchRes)
		if !batchRes.IsError || strings.Contains(batchText, "CONFIRMATION REQUIRED") || !strings.Contains(batchText, "is an Audio item, not a video item") {
			t.Errorf("confirm=%v batch_download_subtitles on Audio: IsError=%v text=%q", confirm, batchRes.IsError, batchText)
		}
	}
	if len(searches) != 0 {
		t.Errorf("unexpected remote subtitle searches on rejected Audio item: %v", searches)
	}
}

func TestMetadata_BatchUpdate_ReportsPerItemErrorsAndHonorsContextCancellation(t *testing.T) {
	validation400 := `{"type":"https://tools.ietf.org/html/rfc9110#section-15.5.1","title":"One or more validation errors occurred.","status":400,"errors":{"dto":["The dto field is required."],"$.LockedFields[0]":["The JSON value could not be converted to MediaBrowser.Model.Entities.MetadataField."]},"traceId":"00-abc123"}`

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Items/ok-1":
				return jsonInto(map[string]any{"Id": "ok-1", "Name": "First Film"}, dest)
			case "/Items/missing-2":
				return &jf.APIError{StatusCode: 404, Body: `{"title":"Not Found","status":404,"traceId":"00-def456"}`}
			case "/Items/bad-post-3":
				return jsonInto(map[string]any{"Id": "bad-post-3", "Name": "Third Film"}, dest)
			case "/Items/ok-2":
				return jsonInto(map[string]any{"Id": "ok-2", "Name": "Second Film"}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
			if endpoint == "/Items/bad-post-3" {
				return &jf.APIError{StatusCode: 400, Body: validation400}
			}
			return nil
		},
	}

	// Partial failure sets IsError=true, strips traceId/RFC noise, and names failed items and reasons.
	partialRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":        "batch_update",
		"item_ids":      []any{"ok-1", "missing-2", "bad-post-3"},
		"locked_fields": []any{"Overview"},
		"dry_run":       false,
		"confirm":       true,
	})
	partialText := resultText(t, partialRes)
	if !partialRes.IsError {
		t.Fatalf("expected IsError=true on partial batch_update failure, got non-error: %s", partialText)
	}
	for _, want := range []string{
		"Batch update failed on 2 of 3 items (updated 1 of 3",
		"missing-2",
		"HTTP 404: Not Found",
		"bad-post-3",
		"Third Film",
		"HTTP 400: $.LockedFields[0]",
		"valid locked_fields values: Cast, Genres",
	} {
		if !strings.Contains(partialText, want) {
			t.Errorf("partial failure output missing %q: %s", want, partialText)
		}
	}
	if strings.Contains(partialText, "traceId") {
		t.Errorf("partial failure leaked raw traceId: %s", partialText)
	}

	// Successful batch_update deduplicates item_ids and echoes item names and applied changes.
	okRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":   "batch_update",
		"item_ids": []any{"ok-1", "OK-1", "ok-2"},
		"tags":     []any{"Festival Pick"},
		"dry_run":  false,
		"confirm":  true,
	})
	okText := resultText(t, okRes)
	if okRes.IsError {
		t.Fatalf("unexpected error on deduplicated batch_update: %s", okText)
	}
	for _, want := range []string{"Updated 2 of 2 items", "'First Film'", "'Second Film'", `tags=["Festival Pick"]`, "0 failures"} {
		if !strings.Contains(okText, want) {
			t.Errorf("successful batch_update output missing %q: %s", want, okText)
		}
	}

	// Context cancellation mid-batch stops remaining items before issuing further GETs.
	cancelServerCtx, cancelServer := context.WithCancel(t.Context())
	defer cancelServer()
	gets := 0
	cancelDirectMC := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			gets++
			return jsonInto(map[string]any{"Id": endpoint, "Name": "Film"}, dest)
		},
		postNoContentFunc: func(callCtx context.Context, _ string, _ url.Values, _ any) error {
			cancelServer()
			<-callCtx.Done()
			return nil
		},
	}
	t3, t4 := mcp.NewInMemoryTransports()
	srv2 := mcp.NewServer(&mcp.Implementation{Name: "cancel-test", Version: "test"}, nil)
	tools.RegisterContentTools(srv2, cancelDirectMC, func(string, *mcp.ToolAnnotations) bool { return true })
	if _, err := srv2.Connect(t.Context(), t3, nil); err != nil {
		t.Fatal(err)
	}
	cs2, err := mcp.NewClient(&mcp.Implementation{Name: "c2", Version: "1"}, nil).Connect(t.Context(), t4, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs2.Close() })
	_, callErr := cs2.CallTool(cancelServerCtx, &mcp.CallToolParams{
		Name: "jellyfin_metadata",
		Arguments: map[string]any{
			"action":   "batch_update",
			"item_ids": []any{"ok-1", "ok-2", "ok-3"},
			"tags":     []any{"Tag A"},
			"dry_run":  false,
			"confirm":  true,
		},
	})
	if callErr == nil {
		t.Fatalf("expected canceled CallTool error when caller context cancels mid-batch")
	}
	if gets != 1 {
		t.Errorf("expected mid-batch cancellation to stop after 1 GET, got %d GETs", gets)
	}
}

func TestMetadata_EmptyListClearingBoundsSingleGetAndExternalIDs(t *testing.T) {
	var posts []contentPost
	itemGets := 0
	userGets := 0
	mc := recordContentPosts(t, &posts)
	mc.getFunc = func(_ context.Context, endpoint string, _ url.Values, dest any) error {
		switch endpoint {
		case "/Users":
			userGets++
			return jsonInto([]map[string]any{{"Id": "user-1", "Policy": map[string]any{"IsAdministrator": true}}}, dest)
		case "/Items/movie-1":
			itemGets++
			return jsonInto(map[string]any{
				"Id":           "movie-1",
				"Name":         "Copper Tide",
				"Tags":         []string{"Old Tag"},
				"Genres":       []string{"Drama"},
				"Studios":      []map[string]any{{"Name": "Harbor Studio"}},
				"LockedFields": []string{"Name"},
			}, dest)
		case "/Items":
			return jsonInto(map[string]any{"Items": []map[string]any{
				{"Id": "movie-1", "Name": "Copper Tide"},
			}}, dest)
		case "/Items/movie-1/ExternalIdInfos":
			return jsonInto([]map[string]any{
				{"Name": "IMDb", "Key": "Imdb", "UrlFormatString": "https://www.imdb.com/title/{0}"},
				{"Name": "TheMovieDb", "Key": "Tmdb", "Type": "Movie", "UrlFormatString": "https://www.themoviedb.org/movie/{0}"},
			}, dest)
		default:
			return &jf.APIError{StatusCode: 404, Body: "Not Found"}
		}
	}

	t.Run("update with tags=[] alone previews clearing and writes empty array with single GET on confirm", func(t *testing.T) {
		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		previewRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "jellyfin_metadata",
			Arguments: map[string]any{"action": "update", "item_id": "  movie-1  ", "tags": []any{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		previewText := resultText(t, previewRes)
		for _, want := range []string{"CONFIRMATION REQUIRED", "Update metadata of 'Copper Tide'?", "tags=[]", "Clearing tags removes all existing values in that list."} {
			if !strings.Contains(previewText, want) {
				t.Errorf("preview missing %q: %s", want, previewText)
			}
		}
		if len(posts) != 0 {
			t.Fatalf("unexpected post before confirm: %v", posts)
		}

		itemGets = 0
		confirmRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "jellyfin_metadata",
			Arguments: map[string]any{"action": "update", "item_id": "  movie-1  ", "tags": []any{}, "confirm": true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if confirmRes.IsError || len(posts) != 1 {
			t.Fatalf("confirmed update failed (%v, %d posts): %s", confirmRes.IsError, len(posts), resultText(t, confirmRes))
		}
		if itemGets != 1 {
			t.Errorf("confirmed ledger update made %d GET /Items/movie-1 calls, want 1", itemGets)
		}
		body := contentBodyJSON(t, posts[0].body)
		tagsSlice, ok := body["Tags"].([]any)
		if !ok || len(tagsSlice) != 0 {
			t.Errorf("posted Tags = %#v, want empty [] slice", body["Tags"])
		}
	})

	t.Run("update with empty genres, tags, studios, and locked_fields paired with trimmed name clears all four lists", func(t *testing.T) {
		posts = nil
		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		args := map[string]any{
			"action":           "update",
			"item_id":          "movie-1",
			"name":             "  Copper Tide Restored  ",
			"genres":           []any{},
			"tags":             []any{},
			"studios":          []any{},
			"locked_fields":    []any{},
			"community_rating": 7.25,
		}
		previewRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(resultText(t, previewRes), "community_rating=7.25") {
			t.Errorf("expected full precision rating preview, got: %s", resultText(t, previewRes))
		}
		args["confirm"] = true
		confirmRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || confirmRes.IsError || len(posts) != 1 {
			t.Fatalf("paired clear failed (%v): %s", err, resultText(t, confirmRes))
		}
		body := contentBodyJSON(t, posts[0].body)
		if body["Name"] != "Copper Tide Restored" {
			t.Errorf("Name = %v, want trimmed 'Copper Tide Restored'", body["Name"])
		}
		for _, key := range []string{"Genres", "Tags", "Studios", "LockedFields"} {
			arr, ok := body[key].([]any)
			if !ok || len(arr) != 0 {
				t.Errorf("%s = %#v, want empty [] slice", key, body[key])
			}
		}
	})

	t.Run("batch_update clears tags with tags=[]", func(t *testing.T) {
		posts = nil
		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		args := map[string]any{
			"action":   "batch_update",
			"item_ids": []any{"movie-1"},
			"tags":     []any{},
			"dry_run":  false,
		}
		previewRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || !strings.Contains(resultText(t, previewRes), "Clearing tags removes all existing values") {
			t.Fatalf("batch_update clear preview = %s (err=%v)", resultText(t, previewRes), err)
		}
		args["confirm"] = true
		confirmRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || confirmRes.IsError || len(posts) != 1 {
			t.Fatalf("batch_update clear failed: %s (err=%v)", resultText(t, confirmRes), err)
		}
		body := contentBodyJSON(t, posts[0].body)
		if arr, ok := body["Tags"].([]any); !ok || len(arr) != 0 {
			t.Errorf("batch_update posted Tags = %#v, want []", body["Tags"])
		}
	})

	t.Run("invalid rating, year, whitespace name, and dry_run+confirm fail before GetUserID", func(t *testing.T) {
		userGets = 0
		for _, bad := range []map[string]any{
			{"action": "update", "item_id": "movie-1", "name": "   "},
			{"action": "update", "item_id": "movie-1", "community_rating": -0.5},
			{"action": "update", "item_id": "movie-1", "community_rating": 10.1},
			{"action": "update", "item_id": "movie-1", "production_year": 0},
			{"action": "update", "item_id": "movie-1", "tags": []any{"a"}, "dry_run": true, "confirm": true},
			{"action": "search", "search_type": "Movie", "search_query": "Copper Tide", "search_year": 0},
		} {
			res := callTool(t, mc, "", "jellyfin_metadata", bad)
			if !res.IsError {
				t.Errorf("expected IsError=true for %v, got: %s", bad, resultText(t, res))
			}
		}
		if userGets != 0 {
			t.Errorf("expected validation errors before GetUserID, got %d /Users calls", userGets)
		}
	})

	t.Run("external_ids projects snake_case provider types with Any fallback and non-stored header", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_metadata", map[string]any{"action": "external_ids", "item_id": "  movie-1  "})
		txt := resultText(t, res)
		if res.IsError {
			t.Fatal(txt)
		}
		for _, want := range []string{
			"Supported external metadata provider types that item movie-1 can be linked to",
			"not external IDs currently stored on the item",
			`"key":"Imdb"`,
			`"type":"Any"`,
			`"key":"Tmdb"`,
			`"type":"Movie"`,
		} {
			if !strings.Contains(txt, want) {
				t.Errorf("external_ids output missing %q: %s", want, txt)
			}
		}
	})
}

func TestSubtitlesLyrics_CueReadPreviewsUploadLyricsBatchFiltersAndPermissions(t *testing.T) {
	const (
		movieID = "bc2988428ae85d9dcc08190d69b0cf2d"
		audioID = "0bd988c513d82c3d4371ef8552c1e2e8"
		emptyID = "2102823c2832fd4909c6594185d2716b"
	)
	var (
		lastSubSearchParams url.Values
		uploadedLyricFile   string
		uploadedLyricText   string
		downloadedSubIDs    []string
		forbidLyricsPolicy  bool
	)

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users/Me":
				if forbidLyricsPolicy {
					return jsonInto(map[string]any{
						"Id":     "u-household",
						"Name":   "viewer",
						"Policy": map[string]any{"IsAdministrator": false, "EnableLyricManagement": false},
					}, dest)
				}
				return &jf.APIError{StatusCode: 400}
			case "/Items":
				return jsonInto(map[string]any{"Items": []map[string]any{
					{"Id": movieID, "Name": "Glass Meridian", "Type": "Movie", "MediaStreams": []any{}},
				}}, dest)
			case "/Items/" + movieID:
				return jsonInto(map[string]any{
					"Id":           movieID,
					"Name":         "Glass Meridian",
					"Type":         "Movie",
					"MediaSources": []any{map[string]any{"Id": movieID}},
					"MediaStreams": []any{
						map[string]any{"Index": float64(0), "Type": "Subtitle", "IsExternal": true, "Language": "eng", "Codec": "subrip", "Path": "/media/Glass Meridian.en.srt"},
						map[string]any{"Index": float64(1), "Type": "Subtitle", "IsExternal": false, "Language": "jpn", "Codec": "pgssub"},
					},
				}, dest)
			case "/Items/" + audioID:
				return jsonInto(map[string]any{
					"Id":        audioID,
					"Name":      "Boot Sequence",
					"Type":      "Audio",
					"Path":      "/media/music/01 - Boot Sequence.flac",
					"HasLyrics": false,
					"MediaStreams": []any{
						map[string]any{"Index": float64(0), "Type": "Audio"},
					},
				}, dest)
			case "/Items/" + emptyID:
				return jsonInto(map[string]any{
					"Id":        emptyID,
					"Name":      "Instrumental Sketch",
					"Type":      "Audio",
					"HasLyrics": false,
				}, dest)
			case "/Items/" + movieID + "/RemoteSearch/Subtitles/en":
				lastSubSearchParams = params
				return jsonInto([]map[string]any{
					{
						"Id":                         "sub-ai",
						"Name":                       "Glass.Meridian.AI.en.srt",
						"ProviderName":               "ExampleSubs",
						"Format":                     "srt",
						"ThreeLetterISOLanguageName": "eng",
						"IsHashMatch":                true,
						"AiTranslated":               true,
						"MachineTranslated":          false,
						"HearingImpaired":            false,
						"Forced":                     false,
					},
					{
						"Id":                         "sub-sdh-hash",
						"Name":                       "Glass.Meridian.23.976.SDH.en.srt",
						"ProviderName":               "ExampleSubs",
						"Format":                     "srt",
						"ThreeLetterISOLanguageName": "eng",
						"IsHashMatch":                true,
						"AiTranslated":               false,
						"MachineTranslated":          false,
						"HearingImpaired":            true,
						"Forced":                     false,
						"FrameRate":                  23.976,
						"CommunityRating":            9.2,
						"Author":                     "SyncCrew",
						"Comment":                    "Retail Blu-ray sync",
					},
				}, dest)
			case "/Audio/" + emptyID + "/Lyrics":
				return &jf.APIError{StatusCode: 404, Body: "Not Found"}
			case "/Audio/" + audioID + "/Lyrics":
				return jsonInto(map[string]any{
					"Metadata": map[string]any{"IsSynced": true, "Offset": float64(5_000_000), "Length": float64(1_850_000_000), "Creator": "Ada"},
					"Lyrics": []any{
						map[string]any{"Start": float64(10_000_000), "Text": "Boot sequence initiated", "Cues": []any{map[string]any{"Start": 0}, map[string]any{"Start": 1}}},
						map[string]any{"Start": float64(45_000_000), "Text": "Systems nominal"},
					},
				}, dest)
			case "/Audio/" + audioID + "/RemoteSearch/Lyrics":
				return jsonInto([]map[string]any{
					{
						"Id":           "lrclib-101",
						"ProviderName": "LrcLib",
						"Lyrics": map[string]any{
							"Metadata": map[string]any{"Artist": "Signal Choir", "Title": "Boot Sequence", "IsSynced": true, "Length": float64(1_850_000_000)},
							"Lyrics": []any{
								map[string]any{"Start": float64(10_000_000), "Text": "Boot sequence initiated", "Cues": []any{map[string]any{"Text": "Boot"}}},
								map[string]any{"Start": float64(45_000_000), "Text": "Systems nominal"},
							},
						},
					},
				}, dest)
			case "/Providers/Lyrics/lrclib-101":
				return jsonInto(map[string]any{
					"Metadata": map[string]any{"IsSynced": true, "Creator": "LrcLib"},
					"Lyrics": []any{
						map[string]any{"Start": float64(10_000_000), "Text": "Boot sequence initiated"},
					},
				}, dest)
			case "/FallbackFont/Fonts":
				return jsonInto([]map[string]any{
					{"Name": "NotoSansCJK-Regular.ttc", "Size": float64(18_500_000), "DateCreated": "2026-05-01T12:00:00Z"},
				}, dest)
			}
			return &jf.APIError{StatusCode: 404}
		},
		getRawFunc: func(_ context.Context, endpoint string, _ url.Values) (string, error) {
			switch endpoint {
			case "/Videos/" + movieID + "/" + movieID + "/Subtitles/0/Stream.srt":
				return "1\n00:00:01,000 --> 00:00:03,000\nPlaceholder subtitle line one.\n\n2\n00:00:10,000 --> 00:00:12,000\nPlaceholder subtitle line two.\n", nil
			case "/Providers/Subtitles/Subtitles/sub-sdh-hash":
				return "1\n00:00:02,000 --> 00:00:04,000\nRemote candidate preview cue.\n", nil
			}
			return "", &jf.APIError{StatusCode: 404, Body: "Not Found"}
		},
		postFunc: func(_ context.Context, endpoint string, _ url.Values, _ any, dest any) error {
			if endpoint == "/Audio/"+audioID+"/RemoteSearch/Lyrics/lrclib-101" {
				return jsonInto(map[string]any{
					"Metadata": map[string]any{"IsSynced": true},
					"Lyrics":   []any{map[string]any{"Start": float64(10_000_000), "Text": "Boot sequence initiated"}},
				}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
			if strings.Contains(endpoint, "/RemoteSearch/Subtitles/") {
				downloadedSubIDs = append(downloadedSubIDs, endpoint)
			}
			return nil
		},
		postRawFunc: func(_ context.Context, endpoint string, params url.Values, body io.Reader, _ int64, _ string) error {
			if endpoint == "/Audio/"+audioID+"/Lyrics" {
				uploadedLyricFile = params.Get("fileName")
				b, _ := io.ReadAll(body)
				uploadedLyricText = string(b)
			}
			return nil
		},
	}

	t.Run("get_subtitle streams cues in RO mode, auto-selects by language, slices window, and rejects bitmap tracks", func(t *testing.T) {
		roCue := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action":      "get_subtitle",
			"item_id":     movieID,
			"language":    "en",
			"end_seconds": 5,
		})
		cueText := resultText(t, roCue)
		if roCue.IsError || !strings.Contains(cueText, "Placeholder subtitle line one.") || strings.Contains(cueText, "Placeholder subtitle line two.") {
			t.Errorf("get_subtitle windowed RO = %s (isError=%v)", cueText, roCue.IsError)
		}

		roStartCue := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action":        "get_subtitle",
			"item_id":       movieID,
			"language":      "en",
			"start_seconds": 8,
		})
		startText := resultText(t, roStartCue)
		if roStartCue.IsError || strings.Contains(startText, "Placeholder subtitle line one.") || !strings.Contains(startText, "Placeholder subtitle line two.") {
			t.Errorf("get_subtitle start_seconds RO = %s (isError=%v)", startText, roStartCue.IsError)
		}

		bitmapErr := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "get_subtitle", "item_id": movieID, "subtitle_index": 1,
		})
		if !bitmapErr.IsError || !strings.Contains(resultText(t, bitmapErr), "bitmap codec 'pgssub'") {
			t.Errorf("expected bitmap codec error, got: %s", resultText(t, bitmapErr))
		}
	})

	t.Run("search_subtitles exposes hash/SDH/AI/fps/rating fields and preview_remote_subtitle previews text", func(t *testing.T) {
		searchRes := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action":                "search_subtitles",
			"item_id":               movieID,
			"is_perfect_match":      true,
			"exclude_ai_translated": true,
		})
		searchText := resultText(t, searchRes)
		if searchRes.IsError || lastSubSearchParams.Get("isPerfectMatch") != "true" {
			t.Fatalf("search_subtitles failed: %s (params=%v)", searchText, lastSubSearchParams)
		}
		for _, want := range []string{`"id":"sub-sdh-hash"`, `"is_hash_match":true`, `"hearing_impaired":true`, `"frame_rate":23.976`, `"community_rating":9.2`, `"author":"SyncCrew"`} {
			if !strings.Contains(searchText, want) {
				t.Errorf("search_subtitles missing %q: %s", want, searchText)
			}
		}
		if strings.Contains(searchText, "sub-ai") {
			t.Errorf("exclude_ai_translated failed to filter AI subtitle: %s", searchText)
		}

		prevSub := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "preview_remote_subtitle", "subtitle_id": "sub-sdh-hash",
		})
		if prevSub.IsError || !strings.Contains(resultText(t, prevSub), "Remote candidate preview cue.") {
			t.Errorf("preview_remote_subtitle = %s", resultText(t, prevSub))
		}
	})

	t.Run("batch_download_subtitles filters non-AI SDH hash matches, deduplicates IDs, and errors when 0 downloaded with errors", func(t *testing.T) {
		downloadedSubIDs = nil
		batchOK := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
			"action":                "batch_download_subtitles",
			"item_ids":              []any{movieID, strings.ToUpper(movieID)},
			"is_perfect_match":      true,
			"is_hearing_impaired":   true,
			"exclude_ai_translated": true,
			"confirm":               true,
		})
		if batchOK.IsError || len(downloadedSubIDs) != 1 || !strings.HasSuffix(downloadedSubIDs[0], "/sub-sdh-hash") {
			t.Errorf("batch_download_subtitles = %s (downloaded=%v)", resultText(t, batchOK), downloadedSubIDs)
		}
	})

	t.Run("lyrics actions reject language, summarize search_lyrics, preview by lyric_id, return non-error on 404 get_lyrics, and upload_lyrics", func(t *testing.T) {
		langErr := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "search_lyrics", "item_id": audioID, "language": "eng",
		})
		if !langErr.IsError || !strings.Contains(resultText(t, langErr), "has no language or translation filter") {
			t.Errorf("expected language rejection on search_lyrics, got: %s", resultText(t, langErr))
		}

		emptyLyric := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "get_lyrics", "item_id": emptyID,
		})
		if emptyLyric.IsError || !strings.Contains(resultText(t, emptyLyric), "No saved lyrics exist for 'Instrumental Sketch'") {
			t.Errorf("expected non-error empty state on 404 get_lyrics, got (isError=%v): %s", emptyLyric.IsError, resultText(t, emptyLyric))
		}

		savedLyric := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "get_lyrics", "item_id": audioID,
		})
		savedText := resultText(t, savedLyric)
		for _, want := range []string{`"start":"00:01.00"`, `"offset":"00:00.50"`, `"word_cue_count":2`} {
			if savedLyric.IsError || !strings.Contains(savedText, want) {
				t.Errorf("formatted get_lyrics missing %q: %s", want, savedText)
			}
		}

		searchLyric := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "search_lyrics", "item_id": audioID,
		})
		sText := resultText(t, searchLyric)
		for _, want := range []string{`"id":"lrclib-101"`, `"line_count":2`, `"[00:01.00] Boot sequence initiated"`} {
			if searchLyric.IsError || !strings.Contains(sText, want) {
				t.Errorf("search_lyrics summary missing %q: %s", want, sText)
			}
		}

		prevLyric := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "preview_remote_lyrics", "lyric_id": "lrclib-101",
		})
		if prevLyric.IsError || !strings.Contains(resultText(t, prevLyric), "read-only preview") || !strings.Contains(resultText(t, prevLyric), "Boot sequence initiated") {
			t.Errorf("preview_remote_lyrics = %s", resultText(t, prevLyric))
		}

		dlLyric := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "download_lyrics", "item_id": audioID, "lyric_id": "lrclib-101",
		})
		if dlLyric.IsError || !strings.Contains(resultText(t, dlLyric), "1 time-synced lines") {
			t.Errorf("download_lyrics = %s", resultText(t, dlLyric))
		}

		upLyric := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
			"action":     "upload_lyrics",
			"item_id":    audioID,
			"file_name":  "Boot Sequence.lrc",
			"lyric_data": "[00:01.00] Boot sequence initiated\n[00:04.50] Systems nominal",
		})
		if upLyric.IsError || uploadedLyricFile != "Boot Sequence.lrc" || !strings.Contains(uploadedLyricText, "Systems nominal") {
			t.Errorf("upload_lyrics = %s (file=%q body=%q)", resultText(t, upLyric), uploadedLyricFile, uploadedLyricText)
		}

		fontsRes := callTool(t, mc, "find-media", "jellyfin_subtitles_lyrics", map[string]any{"action": "fallback_fonts"})
		if fontsRes.IsError || !strings.Contains(resultText(t, fontsRes), "NotoSansCJK-Regular.ttc") || !strings.Contains(resultText(t, fontsRes), "subtitles.m3u8") {
			t.Errorf("fallback_fonts = %s", resultText(t, fontsRes))
		}

		for _, strayCase := range []struct {
			args map[string]any
			want string
		}{
			{map[string]any{"action": "fallback_fonts", "item_id": movieID}, "Parameter(s) item_id do not apply to action 'fallback_fonts'"},
			{map[string]any{"action": "preview_remote_subtitle", "subtitle_id": "sub-1", "item_id": movieID}, "Parameter(s) item_id do not apply to action 'preview_remote_subtitle'"},
			{map[string]any{"action": "preview_remote_lyrics", "lyric_id": "lrclib-101", "item_id": audioID}, "Parameter(s) item_id do not apply to action 'preview_remote_lyrics'"},
			{map[string]any{"action": "download_subtitle", "item_id": movieID, "subtitle_id": "sub-1", "subtitle_index": 0}, "Parameter(s) subtitle_index do not apply to action 'download_subtitle'"},
		} {
			strayRes := callTool(t, mc, "", "jellyfin_subtitles_lyrics", strayCase.args)
			txt := resultText(t, strayRes)
			if !strayRes.IsError || !strings.Contains(txt, strayCase.want) || strings.Contains(txt, "Parameter(s) stray parameters") {
				t.Errorf("stray check %v = %q, want %q", strayCase.args, txt, strayCase.want)
			}
		}

		forbidLyricsPolicy = true
		defer func() { forbidLyricsPolicy = false }()
		permErr := callTool(t, mc, "", "jellyfin_subtitles_lyrics", map[string]any{
			"action": "delete_lyrics", "item_id": audioID,
		})
		if !permErr.IsError || !strings.Contains(resultText(t, permErr), "EnableLyricManagement") || strings.Contains(resultText(t, permErr), "CONFIRMATION REQUIRED") {
			t.Errorf("expected pre-gate EnableLyricManagement rejection, got: %s", resultText(t, permErr))
		}
	})
}

func TestMetadata_ExpandedActionsFieldsAndVersionReadback(t *testing.T) {
	var posts []contentPost
	var lastSearchEndpoint string
	var lastSearchBody map[string]any
	mergedDone := false

	mc := recordContentPosts(t, &posts)
	mc.postFunc = func(_ context.Context, endpoint string, _ url.Values, body any, dest any) error {
		lastSearchEndpoint = endpoint
		lastSearchBody = contentBodyJSON(t, body)
		if endpoint == "/Items/RemoteSearch/MusicAlbum" && lastSearchBody["SearchProviderName"] == "UninstalledProvider" {
			return jsonInto([]map[string]any{}, dest)
		}
		return jsonInto([]map[string]any{
			{
				"Name":               "Harbor Sessions",
				"ProductionYear":     2021,
				"PremiereDate":       "2021-09-14T00:00:00Z",
				"SearchProviderName": "MusicBrainz",
				"ProviderIds":        map[string]any{"MusicBrainzAlbum": "mb-album-1"},
				"AlbumArtist":        map[string]any{"Name": "Sample Ensemble"},
				"Artists":            []map[string]any{{"Name": "Sample Ensemble"}, {"Name": "Avery Vance"}},
				"ImageUrl":           "https://images.example.com/album.jpg",
				"Overview":           "Recorded live.",
			},
		}, dest)
	}
	mc.getFunc = func(_ context.Context, endpoint string, params url.Values, dest any) error {
		switch endpoint {
		case "/Users":
			return jsonInto([]map[string]any{{"Id": "user-1", "Policy": map[string]any{"IsAdministrator": true}}}, dest)
		case "/Items/movie-1":
			return jsonInto(map[string]any{
				"Id":              "movie-1",
				"Name":            "Harbor Lantern",
				"Type":            "Movie",
				"ProductionYear":  2020,
				"LockData":        false,
				"LockedFields":    []string{"Name"},
				"DisplayOrder":    "aired",
				"Genres":          []string{"Drama"},
				"Tags":            []string{"Old Tag"},
				"Studios":         []map[string]any{{"Name": "Coastline Pictures"}},
				"ProviderIds":     map[string]any{"Imdb": "tt0000001", "Tvdb": "999111"},
				"CommunityRating": 7.5,
			}, dest)
		case "/Items/movie-1/MetadataEditor":
			return jsonInto(map[string]any{
				"ContentType":        "",
				"ContentTypeOptions": []map[string]any{},
				"ParentalRatingOptions": []map[string]any{
					{"Name": "PG-13", "Value": "PG-13"},
				},
				"ExternalIdInfos": []map[string]any{
					{"Name": "TheMovieDb", "Key": "Tmdb", "Type": "Movie"},
					{"Name": "TheMovieDb", "Key": "TmdbCollection", "Type": "BoxSet"},
				},
				"Countries": []map[string]any{{"Name": "United States", "TwoLetterISORegionName": "US"}},
				"Cultures":  []map[string]any{{"Name": "English", "TwoLetterISOLanguageName": "en"}},
			}, dest)
		case "/Items/movie-1/ExternalIdInfos":
			return jsonInto([]map[string]any{
				{"Name": "TheMovieDb", "Key": "Tmdb", "Type": "Movie"},
				{"Name": "TheMovieDb", "Key": "TmdbCollection", "Type": "BoxSet"},
			}, dest)
		case "/Items/folder-1":
			return jsonInto(map[string]any{"Id": "folder-1", "Name": "Mixed Media Folder", "Type": "Folder"}, dest)
		case "/Items/folder-1/MetadataEditor":
			return jsonInto(map[string]any{
				"ContentType": "movies",
				"ContentTypeOptions": []map[string]any{
					{"Name": "Movies", "Value": "movies"},
					{"Name": "Music Videos", "Value": "musicvideos"},
				},
			}, dest)
		case "/Videos/movie-1/AdditionalParts":
			return jsonInto(map[string]any{
				"Items": []map[string]any{
					{"Id": "part-2", "Name": "Harbor Lantern - Part 2", "Type": "Video", "Path": "/media/Harbor Lantern-pt2.mkv", "IndexNumber": 2, "RunTimeTicks": int64(36000000000)},
				},
			}, dest)
		case "/Items/bad-slug":
			return &jf.APIError{StatusCode: 400, Body: "Bad Request"}
		case "/Items/server-err":
			return &jf.APIError{StatusCode: 500, Body: "Internal Server Error"}
		case "/Items":
			ids := params.Get("Ids")
			if strings.Contains(ids, "audio-item") {
				return jsonInto(map[string]any{"Items": []map[string]any{
					{"Id": "v1", "Name": "Night Ferry", "Type": "Movie", "ProductionYear": 2021},
					{"Id": "audio-item", "Name": "Theme Track", "Type": "Audio"},
				}}, dest)
			}
			if mergedDone {
				return jsonInto(map[string]any{"Items": []map[string]any{
					{
						"Id":   "v2",
						"Name": "Night Ferry",
						"Type": "Movie",
						"MediaSources": []map[string]any{
							{"Id": "v2", "Name": "Night Ferry - 4K", "Type": "Default", "Container": "mkv", "MediaStreams": []any{map[string]any{"Type": "Video", "DisplayTitle": "4K HEVC"}}},
							{"Id": "v1", "Name": "Night Ferry - 1080p", "Type": "Grouping", "Container": "mkv", "MediaStreams": []any{map[string]any{"Type": "Video", "DisplayTitle": "1080p H264"}}},
						},
					},
				}}, dest)
			}
			return jsonInto(map[string]any{"Items": []map[string]any{
				{"Id": "v1", "Name": "Night Ferry", "Type": "Movie", "ProductionYear": 2021, "MediaStreams": []any{map[string]any{"Type": "Video", "DisplayTitle": "1080p H264"}}},
				{"Id": "v2", "Name": "Night Ferry", "Type": "Movie", "ProductionYear": 2021, "MediaStreams": []any{map[string]any{"Type": "Video", "DisplayTitle": "4K HEVC"}}},
			}}, dest)
		}
		return &jf.APIError{StatusCode: 404, Body: "Not Found"}
	}
	origPostNoContent := mc.postNoContentFunc
	mc.postNoContentFunc = func(ctx context.Context, endpoint string, params url.Values, body any) error {
		if endpoint == "/Videos/MergeVersions" {
			mergedDone = true
		}
		return origPostNoContent(ctx, endpoint, params, body)
	}

	t.Run("search validates 9 types, guides Episode/Audio, sends provider/language/disabled filters, and projects rich fields", func(t *testing.T) {
		epRes := callTool(t, mc, "find-media", "jellyfin_metadata", map[string]any{
			"action": "search", "search_type": "Episode", "search_query": "Pilot",
		})
		if !epRes.IsError || !strings.Contains(resultText(t, epRes), "search_type='Series'") {
			t.Errorf("expected guided Episode search error, got: %s", resultText(t, epRes))
		}

		okRes := callTool(t, mc, "find-media", "jellyfin_metadata", map[string]any{
			"action":                     "search",
			"search_type":                "musicalbum",
			"search_query":               "Harbor Sessions",
			"provider_name":              "MusicBrainz",
			"search_language":            "ja-JP",
			"include_disabled_providers": true,
			"provider_ids":               map[string]any{"musicbrainzalbum": "mb-album-1"},
		})
		okText := resultText(t, okRes)
		if okRes.IsError || lastSearchEndpoint != "/Items/RemoteSearch/MusicAlbum" {
			t.Fatalf("search failed (endpoint=%s): %s", lastSearchEndpoint, okText)
		}
		for _, want := range []string{`"search_provider_name":"MusicBrainz"`, `"premiere_date":"2021-09-14"`, `"album_artist":"Sample Ensemble"`, `"Avery Vance"`, `"image_url":"https://images.example.com/album.jpg"`} {
			if !strings.Contains(okText, want) {
				t.Errorf("search output missing %q: %s", want, okText)
			}
		}

		zeroRes := callTool(t, mc, "find-media", "jellyfin_metadata", map[string]any{
			"action": "search", "search_type": "MusicAlbum", "search_query": "Harbor Sessions", "provider_name": "UninstalledProvider",
		})
		if zeroRes.IsError || !strings.Contains(resultText(t, zeroRes), "may not be installed or enabled") {
			t.Errorf("expected 0-hit provider hint, got: %s", resultText(t, zeroRes))
		}
	})

	t.Run("apply supports replace_all_images=false and rejects unsupported provider_name against ExternalIdInfos", func(t *testing.T) {
		posts = nil
		badProv := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
			"action": "apply", "item_id": "movie-1", "provider_name": "Tvdb", "provider_id": "123",
		})
		if !badProv.IsError || !strings.Contains(resultText(t, badProv), "not supported for item 'movie-1'") {
			t.Errorf("expected unsupported provider error, got: %s", resultText(t, badProv))
		}

		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		args := map[string]any{
			"action":             "apply",
			"item_id":            "movie-1",
			"provider_ids":       map[string]any{"tmdb": "555"},
			"name":               "Harbor Lantern",
			"production_year":    2020,
			"replace_all_images": false,
		}
		prev, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || !strings.Contains(resultText(t, prev), "replace_all_images=false") {
			t.Fatalf("apply preview = %s (err=%v)", resultText(t, prev), err)
		}
		args["confirm"] = true
		applied, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || applied.IsError || len(posts) != 1 {
			t.Fatalf("apply confirm = %s (err=%v, posts=%d)", resultText(t, applied), err, len(posts))
		}
		if got := posts[0].params.Get("ReplaceAllImages"); got != "false" {
			t.Errorf("ReplaceAllImages = %q, want false", got)
		}
	})

	t.Run("update validates locked_fields pre-gate, merges provider_ids removals, writes extended editor fields, and previews before values", func(t *testing.T) {
		posts = nil
		badLock := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
			"action": "update", "item_id": "movie-1", "locked_fields": []any{"ProductionYear"},
		})
		if !badLock.IsError || !strings.Contains(resultText(t, badLock), "lock_data=true") || strings.Contains(resultText(t, badLock), "CONFIRMATION REQUIRED") {
			t.Errorf("expected pre-gate locked_fields error, got: %s", resultText(t, badLock))
		}

		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		args := map[string]any{
			"action":        "update",
			"item_id":       "movie-1",
			"display_order": "dvd",
			"lock_data":     true,
			"locked_fields": []any{"overview"},
			"provider_ids":  map[string]any{"tvdb": ""},
			"fields": map[string]any{
				"original_title":              "Lantern no Minato",
				"tagline":                     "Light across the bay",
				"critic_rating":               92,
				"premiere_date":               "2020-10-05",
				"index_number":                2,
				"parent_index_number":         0,
				"airs_before_season_number":   2,
				"airs_before_episode_number":  1,
				"video_3d_format":             "halfsidebyside",
				"preferred_metadata_language": "ja",
				"people":                      []any{map[string]any{"name": "Avery Vance", "type": "Director", "role": ""}},
			},
		}
		dryArgs := maps.Clone(args)
		dryArgs["dry_run"] = true
		dryRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: dryArgs})
		dryText := resultText(t, dryRes)
		if err != nil || dryRes.IsError || !strings.Contains(dryText, `display_order="dvd" (was "aired")`) || !strings.Contains(dryText, "Tvdb=<remove>") {
			t.Fatalf("dry_run diff output = %s (err=%v)", dryText, err)
		}

		prev, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || !strings.Contains(resultText(t, prev), "CONFIRMATION REQUIRED") {
			t.Fatalf("preview = %s (err=%v)", resultText(t, prev), err)
		}
		args["confirm"] = true
		done, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || done.IsError || len(posts) != 1 {
			t.Fatalf("confirmed update = %s (err=%v, posts=%d)", resultText(t, done), err, len(posts))
		}
		body := contentBodyJSON(t, posts[0].body)
		if body["DisplayOrder"] != "dvd" || body["LockData"] != true || body["Video3DFormat"] != "HalfSideBySide" {
			t.Errorf("unexpected updated DTO fields: %v", body)
		}
		pids, _ := body["ProviderIds"].(map[string]any)
		if pids["Imdb"] != "tt0000001" || pids["Tvdb"] != nil {
			t.Errorf("expected Tvdb removed and Imdb preserved in ProviderIds, got: %v", pids)
		}
	})

	t.Run("content_type validates ContentTypeOptions and posts override", func(t *testing.T) {
		posts = nil
		emptyCT := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
			"action": "content_type", "item_id": "movie-1", "content_type": "movies",
		})
		if !emptyCT.IsError || !strings.Contains(resultText(t, emptyCT), "empty content_type_options") {
			t.Errorf("expected empty ContentTypeOptions error, got: %s", resultText(t, emptyCT))
		}

		badCT := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
			"action": "content_type", "item_id": "folder-1", "content_type": "books",
		})
		if !badCT.IsError || !strings.Contains(resultText(t, badCT), "movies, musicvideos") {
			t.Errorf("expected invalid content_type error, got: %s", resultText(t, badCT))
		}

		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		args := map[string]any{"action": "content_type", "item_id": "folder-1", "content_type": "Music Videos"}
		prev, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || !strings.Contains(resultText(t, prev), `to "musicvideos" (was "movies")`) {
			t.Fatalf("content_type preview = %s (err=%v)", resultText(t, prev), err)
		}
		args["confirm"] = true
		okRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || okRes.IsError || len(posts) != 1 || posts[0].endpoint != "/Items/folder-1/ContentType" || posts[0].params.Get("contentType") != "musicvideos" {
			t.Fatalf("content_type confirm = %s (posts=%v)", resultText(t, okRes), posts)
		}
	})

	t.Run("editor_info projects compact options plus current_item, external_ids disambiguates duplicate names, additional_parts works in RO mode", func(t *testing.T) {
		edRes := callTool(t, mc, "find-media", "jellyfin_metadata", map[string]any{"action": "editor_info", "item_id": "movie-1"})
		edText := resultText(t, edRes)
		if edRes.IsError {
			t.Fatal(edText)
		}
		for _, want := range []string{`"countries_count":1`, `"cultures_count":1`, `"current_item"`, `"lock_data":false`, `"Tvdb":"999111"`, `"TheMovieDb (BoxSet)"`, `"content_type_note"`} {
			if !strings.Contains(edText, want) {
				t.Errorf("editor_info missing %q: %s", want, edText)
			}
		}
		if strings.Contains(edText, "TwoLetterISORegionName") {
			t.Errorf("editor_info leaked raw Countries dump: %s", edText)
		}

		extRes := callTool(t, mc, "find-media", "jellyfin_metadata", map[string]any{"action": "external_ids", "item_id": "movie-1"})
		if extRes.IsError || !strings.Contains(resultText(t, extRes), `"display_name":"TheMovieDb (BoxSet)"`) {
			t.Errorf("external_ids = %s", resultText(t, extRes))
		}

		partsRes := callTool(t, mc, "find-media", "jellyfin_metadata", map[string]any{"action": "additional_parts", "item_id": "movie-1"})
		if partsRes.IsError || !strings.Contains(resultText(t, partsRes), `"part_count":1`) || !strings.Contains(resultText(t, partsRes), "Harbor Lantern - Part 2") {
			t.Errorf("additional_parts = %s", resultText(t, partsRes))
		}

		roBlocked := callTool(t, mc, "find-media", "jellyfin_metadata", map[string]any{"action": "update", "item_id": "movie-1", "name": "Blocked"})
		roBlockedText := resultText(t, roBlocked)
		if !roBlocked.IsError || (!strings.Contains(roBlockedText, "disabled in read-only mode") && !strings.Contains(roBlockedText, "does not equal any of")) {
			t.Errorf("expected RO mode write refusal, got: %s", roBlockedText)
		}
	})

	t.Run("merge_versions deduplicates, rejects non-video items, shows year, and reports surviving primary ID; split_versions rejects 400 and 500", func(t *testing.T) {
		posts = nil
		dupMerge := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
			"action": "merge_versions", "item_ids": []any{"v1", "V1"},
		})
		if !dupMerge.IsError || !strings.Contains(resultText(t, dupMerge), "2 distinct item IDs") {
			t.Errorf("expected duplicate merge_versions error, got: %s", resultText(t, dupMerge))
		}

		audioMerge := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
			"action": "merge_versions", "item_ids": []any{"v1", "audio-item"},
		})
		if !audioMerge.IsError || !strings.Contains(resultText(t, audioMerge), "is an Audio item, not a video item") {
			t.Errorf("expected non-video merge error, got: %s", resultText(t, audioMerge))
		}

		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		args := map[string]any{"action": "merge_versions", "item_ids": []any{"v1", "v2"}}
		prev, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		if err != nil || !strings.Contains(resultText(t, prev), "'Night Ferry (2021) [1080p H264]'") {
			t.Fatalf("merge_versions preview = %s (err=%v)", resultText(t, prev), err)
		}
		args["confirm"] = true
		mergedRes, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: args})
		mergedText := resultText(t, mergedRes)
		if err != nil || mergedRes.IsError || !strings.Contains(mergedText, `"primary_item_id":"v2"`) || !strings.Contains(mergedText, "4K HEVC") {
			t.Fatalf("confirmed merge_versions = %s (err=%v)", mergedText, err)
		}

		for _, badID := range []string{"bad-slug", "server-err"} {
			splitBad := callTool(t, mc, "", "jellyfin_metadata", map[string]any{"action": "split_versions", "item_id": badID})
			if !splitBad.IsError || strings.Contains(resultText(t, splitBad), "CONFIRMATION REQUIRED") {
				t.Errorf("expected pre-gate split_versions error for %s, got: %s", badID, resultText(t, splitBad))
			}
		}
	})
}

func TestMetadata_ListDeltasPerItemMergeAndConflictChecks(t *testing.T) {
	var posts []contentPost
	mc := recordContentPosts(t, &posts)
	items := map[string]map[string]any{
		"movie-a": {
			"Id":      "movie-a",
			"Name":    "Copper Tide",
			"Tags":    []any{"Coastal", "Legacy"},
			"Genres":  []any{"Drama", "Mystery"},
			"Studios": []any{map[string]any{"Name": "Harbor Films"}, map[string]any{"Name": "Old Pier"}},
		},
		"movie-b": {
			"Id":      "movie-b",
			"Name":    "Glass Meridian",
			"Tags":    []any{"Noir", "Legacy"},
			"Genres":  []any{"Thriller"},
			"Studios": []any{map[string]any{"Name": "Old Pier"}},
		},
	}
	mc.getFunc = func(_ context.Context, endpoint string, params url.Values, dest any) error {
		switch endpoint {
		case "/Users":
			return jsonInto([]map[string]any{{"Id": "user-1", "Policy": map[string]any{"IsAdministrator": true}}}, dest)
		case "/Items/movie-a":
			return jsonInto(maps.Clone(items["movie-a"]), dest)
		case "/Items/movie-b":
			return jsonInto(maps.Clone(items["movie-b"]), dest)
		case "/Items":
			var batch []map[string]any
			for _, id := range strings.Split(params.Get("Ids"), ",") {
				if it, ok := items[id]; ok {
					batch = append(batch, maps.Clone(it))
				}
			}
			return jsonInto(map[string]any{"Items": batch}, dest)
		default:
			return fmt.Errorf("unexpected GET %s", endpoint)
		}
	}

	// Reject combining full replacement tags with fields.add_tags.
	conflictRes := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":  "update",
		"item_id": "movie-a",
		"tags":    []any{"Override"},
		"fields":  map[string]any{"add_tags": []any{"Festival"}},
	})
	if !conflictRes.IsError || !strings.Contains(resultText(t, conflictRes), "Conflicting tag parameters") {
		t.Fatalf("expected conflicting tag parameters error, got: %s", resultText(t, conflictRes))
	}

	// Reject blank delta entries.
	blankDelta := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":  "update",
		"item_id": "movie-a",
		"fields":  map[string]any{"add_tags": []any{"   "}},
	})
	if !blankDelta.IsError || !strings.Contains(resultText(t, blankDelta), "fields.add_tags cannot contain blank") {
		t.Fatalf("expected blank delta error, got: %s", resultText(t, blankDelta))
	}

	// Under --disable-destructive, dry_run=true notes writes are refused instead of suggesting applying.
	mc.disableDestructive = true
	roDry := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
		"action":   "batch_update",
		"item_ids": []any{"movie-a", "movie-b"},
		"fields":   map[string]any{"add_tags": []any{"Festival"}, "remove_tags": []any{"legacy"}},
	})
	mc.disableDestructive = false
	if roDry.IsError {
		t.Fatalf("disabled dry_run failed: %s", resultText(t, roDry))
	}
	roDryText := resultText(t, roDry)
	if !strings.Contains(roDryText, "--disable-destructive") || strings.Contains(roDryText, "To apply, call again") {
		t.Errorf("expected --disable-destructive dry_run footer, got: %s", roDryText)
	}

	studioNames := func(raw any) []string {
		var out []string
		for _, elem := range jf.ToSlice(raw) {
			if m := jf.ToMap(elem); m != nil {
				out = append(out, jf.GetString(m, "Name"))
			}
		}
		return out
	}

	// Normal batch_update merges tags, genres, and studios per item while preserving distinct existing items.
	cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
	batchArgs := map[string]any{
		"action":   "batch_update",
		"item_ids": []any{"movie-a", "movie-b"},
		"dry_run":  false,
		"fields": map[string]any{
			"add_tags":       []any{"Festival"},
			"remove_tags":    []any{"legacy"},
			"add_genres":     []any{"Indie"},
			"remove_genres":  []any{"mystery"},
			"add_studios":    []any{"Beacon Pictures"},
			"remove_studios": []any{"old pier"},
		},
	}
	prev, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: batchArgs})
	prevText := resultText(t, prev)
	if err != nil || !strings.Contains(prevText, "CONFIRMATION REQUIRED") {
		t.Fatalf("batch_update preview = %s (err=%v)", prevText, err)
	}
	if !strings.Contains(prevText, `'Copper Tide' (genres=["Drama", "Indie"]`) || !strings.Contains(prevText, `tags=["Coastal", "Festival"]`) || !strings.Contains(prevText, `'Glass Meridian' (genres=["Thriller", "Indie"]`) || !strings.Contains(prevText, `tags=["Noir", "Festival"]`) {
		t.Errorf("expected per-item merged diff preview, got: %s", prevText)
	}

	batchArgs["confirm"] = true
	done, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: batchArgs})
	if err != nil || done.IsError || len(posts) != 2 {
		t.Fatalf("confirmed batch_update = %s (err=%v, posts=%d)", resultText(t, done), err, len(posts))
	}
	bodyA := contentBodyJSON(t, posts[0].body)
	bodyB := contentBodyJSON(t, posts[1].body)
	if gotTagsA := jf.ToStringSlice(bodyA["Tags"]); !slices.Equal(gotTagsA, []string{"Coastal", "Festival"}) {
		t.Errorf("Copper Tide tags = %v, want [Coastal Festival]", gotTagsA)
	}
	if gotTagsB := jf.ToStringSlice(bodyB["Tags"]); !slices.Equal(gotTagsB, []string{"Noir", "Festival"}) {
		t.Errorf("Glass Meridian tags = %v, want [Noir Festival]", gotTagsB)
	}

	// Single-item update deduplicates case-insensitive add_tags against existing tags, preserving original casing.
	posts = nil
	singleArgs := map[string]any{
		"action":  "update",
		"item_id": "movie-a",
		"fields":  map[string]any{"add_tags": []any{"coastal", "Spotlight"}, "remove_tags": []any{"legacy"}},
	}
	singlePrev, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: singleArgs})
	if err != nil || !strings.Contains(resultText(t, singlePrev), "CONFIRMATION REQUIRED") {
		t.Fatalf("single update preview = %s (err=%v)", resultText(t, singlePrev), err)
	}
	singleArgs["confirm"] = true
	singleDone, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_metadata", Arguments: singleArgs})
	if err != nil || singleDone.IsError || len(posts) != 1 {
		t.Fatalf("single update confirm = %s (err=%v, posts=%d)", resultText(t, singleDone), err, len(posts))
	}
	singleBody := contentBodyJSON(t, posts[0].body)
	if gotSingleTags := jf.ToStringSlice(singleBody["Tags"]); !slices.Equal(gotSingleTags, []string{"Coastal", "Spotlight"}) {
		t.Errorf("single update deduplicated tags = %v, want [Coastal Spotlight]", gotSingleTags)
	}
	if gotGenresA := jf.ToStringSlice(bodyA["Genres"]); !slices.Equal(gotGenresA, []string{"Drama", "Indie"}) {
		t.Errorf("Copper Tide genres = %v, want [Drama Indie]", gotGenresA)
	}
	if gotStudiosA := studioNames(bodyA["Studios"]); !slices.Equal(gotStudiosA, []string{"Harbor Films", "Beacon Pictures"}) {
		t.Errorf("Copper Tide studios = %v, want [Harbor Films Beacon Pictures]", gotStudiosA)
	}
	if gotStudiosB := studioNames(bodyB["Studios"]); !slices.Equal(gotStudiosB, []string{"Beacon Pictures"}) {
		t.Errorf("Glass Meridian studios = %v, want [Beacon Pictures]", gotStudiosB)
	}
}

func TestContent_RemoteImageSSRFLyricsOutputCapAndMergeVersionsBatchCap(t *testing.T) {
	const itemHex = "11111111222233334444555566667777"

	t.Run("images remote_download blocks RFC1918 LAN, link-local, trailing-dot localhost, internal, and nip.io SSRF URLs", func(t *testing.T) {
		posts := 0
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if strings.HasSuffix(endpoint, "/Images") {
					return jsonInto([]map[string]any{}, dest)
				}
				return nil
			},
			postNoContentFunc: func(context.Context, string, url.Values, any) error {
				posts++
				return nil
			},
		}
		for _, badURL := range []string{
			"http://192.168.0.10/poster.jpg",
			"http://10.0.0.1/poster.jpg",
			"http://172.17.0.1:8080/poster.jpg",
			"http://169.254.169.254/latest/meta-data/",
			"http://localhost./poster.jpg",
			"http://host.docker.internal/poster.jpg",
			"http://127.0.0.1.nip.io/poster.jpg",
		} {
			res := callTool(t, mc, "", "jellyfin_images", map[string]any{
				"action":    "remote_download",
				"item_id":   itemHex,
				"image_url": badURL,
			})
			if !res.IsError {
				t.Errorf("remote_download unexpectedly accepted SSRF URL %q: %s", badURL, resultText(t, res))
			}
		}
		if posts != 0 {
			t.Errorf("remote_download sent %d posts for blocked SSRF URLs, want 0", posts)
		}
	})

	t.Run("get_lyrics and preview_remote_lyrics cap output at 12000 runes with truncation notice", func(t *testing.T) {
		longLines := make([]map[string]any, 400)
		for i := range longLines {
			longLines[i] = map[string]any{
				"Start": int64(i) * jf.TicksPerSecond,
				"Text":  fmt.Sprintf("Verse line %03d: %s", i+1, strings.Repeat("la ", 25)),
			}
		}
		hugeLyricDTO := map[string]any{
			"Metadata": map[string]any{"Artist": "Harbor Choir", "Title": "Endless Sea", "IsSynced": true},
			"Lyrics":   longLines,
		}
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				switch endpoint {
				case "/Audio/" + itemHex + "/Lyrics", "/Providers/Lyrics/lyric-remote-1":
					return jsonInto(hugeLyricDTO, dest)
				}
				return &jf.APIError{StatusCode: 404, Body: "not found"}
			},
		}

		for _, call := range []map[string]any{
			{"action": "get_lyrics", "item_id": itemHex},
			{"action": "preview_remote_lyrics", "lyric_id": "lyric-remote-1"},
		} {
			res := callTool(t, mc, "", "jellyfin_subtitles_lyrics", call)
			txt := resultText(t, res)
			if res.IsError {
				t.Fatalf("%v unexpected error: %s", call, txt)
			}
			if !strings.Contains(txt, "[Truncated at 12000 of ") || !strings.Contains(txt, "(400 total lines)") {
				t.Errorf("%v missing 12000-rune truncation notice, got len=%d tail=%q", call, len([]rune(txt)), txt[max(0, len(txt)-200):])
			}
			if runeLen := len([]rune(txt)); runeLen > 12_500 {
				t.Errorf("%v output rune count = %d, want bounded near 12000", call, runeLen)
			}
		}
	})

	t.Run("metadata merge_versions enforces batch size cap of 50", func(t *testing.T) {
		tooMany := make([]any, 51)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("%032x", i+1)
		}
		apiCalls := 0
		mc := &mockClient{
			getFunc: func(context.Context, string, url.Values, any) error {
				apiCalls++
				return nil
			},
		}
		res := callTool(t, mc, "", "jellyfin_metadata", map[string]any{
			"action":   "merge_versions",
			"item_ids": tooMany,
		})
		if !res.IsError || !strings.Contains(resultText(t, res), "maximum 50") || apiCalls != 0 {
			t.Errorf("merge_versions >50 cap = %s (apiCalls=%d)", resultText(t, res), apiCalls)
		}
	})
}
