package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// maxUploadBytes bounds a decoded image or subtitle upload. Jellyfin receives
// either as base64 in a request body, and Kestrel's default request-body limit
// of 30,000,000 bytes, which Jellyfin 10.11 and 12 neither raise nor let an
// administrator change, admits the base64 form of this size. A larger body
// fails with an uninformative 500.
const maxUploadBytes = 20 << 20

// maxSubtitleOutputRunes caps text returned by get_subtitle,
// preview_remote_subtitle, get_lyrics, and preview_remote_lyrics so a single
// transcript or lyric file cannot blow out the caller's context window.
const maxSubtitleOutputRunes = 12_000

// decodedUploadHead holds whitespace-stripped base64 text, its full decoded
// byte length, and up to the first 512 decoded bytes for content-type sniffing.
type decodedUploadHead struct {
	text string
	size int
	head []byte
}

// decodeBase64Head strips whitespace from s, counts its decoded byte length up
// to limit+1 without buffering the full body, and returns up to 512 leading bytes.
func decodeBase64Head(s string, limit int) (decodedUploadHead, error) {
	text := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	if text == "" {
		return decodedUploadHead{}, errors.New("the data is empty")
	}
	dec := base64.NewDecoder(base64.StdEncoding, strings.NewReader(text))
	head := make([]byte, 512)
	n, err := io.ReadFull(dec, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return decodedUploadHead{}, err
	}
	head = head[:n]
	rest, err := io.Copy(io.Discard, io.LimitReader(dec, int64(limit-n)+1))
	if err != nil {
		return decodedUploadHead{}, err
	}
	return decodedUploadHead{
		text: text,
		size: n + int(rest),
		head: head,
	}, nil
}

func formatStringSlice(vals []string) string {
	quoted := make([]string, len(vals))
	for i, v := range vals {
		quoted[i] = fmt.Sprintf("%q", v)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func deduplicateIDs(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		key := jf.NormalizeID(id)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(id))
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, id)
	}
	return out
}

func pathBaseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func isVideoItemType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "movie", "episode", "video", "musicvideo", "trailer", "recording":
		return true
	default:
		return false
	}
}

func indefiniteArticle(word string) string {
	trimmed := strings.TrimSpace(word)
	if trimmed == "" {
		return "a"
	}
	switch unicode.ToLower(rune(trimmed[0])) {
	case 'a', 'e', 'i', 'o', 'u':
		return "an"
	default:
		return "a"
	}
}

func fetchItemMediaStreamsBestEffort(ctx context.Context, client jf.Client, itemID string) (map[string]any, error) {
	userID, _ := client.GetUserID(ctx)
	params := url.Values{"Fields": {"MediaStreams,Path"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var item map[string]any
	err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), params, &item)
	return item, err
}

func deleteTargetFetchErr(itemID, fileKind string, err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusBadRequest {
			return jf.ErrResultWithHint(missingItemIDHint, "item_id %q is not a valid Jellyfin item ID (expected a 32-character hex ID). No %s files changed.", itemID, fileKind)
		}
		if apiErr.StatusCode == http.StatusNotFound {
			return jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found. No %s files changed.", itemID, fileKind)
		}
	}
	return jf.ErrResult("Jellyfin API error checking item %q: %v. No %s files changed.", itemID, err, fileKind)
}

func stripDeserializerNoise(msg string) string {
	for _, marker := range []string{" Path: ", " | Path:", " | LineNumber:", " | BytePositionInLine:"} {
		if idx := strings.Index(msg, marker); idx > 0 {
			msg = strings.TrimSpace(msg[:idx])
		}
	}
	return msg
}

func summarizeJellyfinError(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *jf.APIError
	if !errors.As(err, &apiErr) {
		return err.Error()
	}
	body := strings.TrimSpace(apiErr.Body)
	if body == "" {
		return fmt.Sprintf("HTTP %d", apiErr.StatusCode)
	}
	var problem map[string]any
	if json.Unmarshal([]byte(body), &problem) == nil && problem != nil {
		var specific []string
		var fallback []string
		if errsMap := jf.ToMap(problem["errors"]); len(errsMap) > 0 {
			keys := make([]string, 0, len(errsMap))
			for k := range errsMap {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				for _, rawMsg := range jf.ToSlice(errsMap[k]) {
					msg, ok := rawMsg.(string)
					if !ok || strings.TrimSpace(msg) == "" {
						continue
					}
					msg = stripDeserializerNoise(strings.TrimSpace(msg))
					if k == "dto" || k == "request" {
						fallback = append(fallback, msg)
					} else {
						specific = append(specific, fmt.Sprintf("%s: %s", k, msg))
					}
				}
			}
		}
		chosen := specific
		if len(chosen) == 0 {
			chosen = fallback
		}
		var detail string
		switch {
		case len(chosen) > 0:
			detail = strings.Join(chosen, "; ")
		case jf.GetString(problem, "detail") != "":
			detail = stripDeserializerNoise(jf.GetString(problem, "detail"))
		case jf.GetString(problem, "title") != "":
			detail = jf.GetString(problem, "title")
		default:
			detail = body
		}
		if strings.Contains(detail, "MetadataField") || strings.Contains(detail, "LockedFields") {
			detail += " (valid locked_fields values: Cast, Genres, ProductionLocations, Studios, Tags, Name, Overview, Runtime, OfficialRating)"
		}
		return fmt.Sprintf("HTTP %d: %s", apiErr.StatusCode, detail)
	}
	return fmt.Sprintf("HTTP %d: %s", apiErr.StatusCode, body)
}

var iso6391To6392 = map[string]string{
	"ar": "ara", "bg": "bul", "ca": "cat", "cs": "ces", "cy": "cym", "da": "dan",
	"de": "deu", "el": "ell", "en": "eng", "eo": "epo", "es": "spa", "et": "est",
	"eu": "eus", "fa": "fas", "fi": "fin", "fr": "fra", "ga": "gle", "gl": "glg",
	"gu": "guj", "he": "heb", "hi": "hin", "hr": "hrv", "hu": "hun", "hy": "hye",
	"id": "ind", "is": "isl", "it": "ita", "ja": "jpn", "ka": "kat", "kn": "kan",
	"ko": "kor", "la": "lat", "lt": "lit", "lv": "lav", "mk": "mkd", "ml": "mal",
	"mr": "mar", "ms": "msa", "my": "mya", "nb": "nob", "ne": "nep", "nl": "nld",
	"nn": "nno", "no": "nor", "pa": "pan", "pl": "pol", "pt": "por", "ro": "ron",
	"ru": "rus", "si": "sin", "sk": "slk", "sl": "slv", "sq": "sqi", "sr": "srp",
	"sv": "swe", "sw": "swa", "ta": "tam", "te": "tel", "th": "tha", "tl": "tgl",
	"tr": "tur", "uk": "ukr", "ur": "urd", "uz": "uzb", "vi": "vie", "zh": "zho",
	"zu": "zul",
	// Common bibliographic 3-letter aliases and language names:
	"fre": "fra", "ger": "deu", "chi": "zho", "dut": "nld", "gre": "ell", "cze": "ces",
	"rum": "ron", "ice": "isl", "alb": "sqi", "arm": "hye", "baq": "eus", "bur": "mya",
	"geo": "kat", "mac": "mkd", "may": "msa", "per": "fas", "slo": "slk", "tib": "bod",
	"wel":     "cym",
	"english": "eng", "spanish": "spa", "french": "fra", "german": "deu", "japanese": "jpn",
	"italian": "ita", "portuguese": "por", "russian": "rus", "chinese": "zho", "korean": "kor",
	"arabic": "ara", "dutch": "nld", "polish": "pol", "swedish": "swe", "turkish": "tur",
}

func normalizeSubtitleLanguage3(ctx context.Context, client jf.Client, raw, fieldName string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", nil
	}
	if mapped, ok := iso6391To6392[trimmed]; ok {
		return mapped, nil
	}
	if len(trimmed) == 3 && isASCIIAlpha(trimmed) {
		return trimmed, nil
	}
	return jf.ResolveCultureISO6392(ctx, client, trimmed, fieldName)
}

func normalizeSearchSubtitleLang(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "en"
	}
	if len(trimmed) > 3 {
		if mapped, ok := iso6391To6392[trimmed]; ok {
			return mapped
		}
	}
	return trimmed
}

func isASCIIAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return len(s) > 0
}

func RegisterContentTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	registerMetadataTool(server, client, enabled)
	registerSubtitlesLyricsTool(server, client, enabled)
	registerImagesTool(server, client, enabled)
}
