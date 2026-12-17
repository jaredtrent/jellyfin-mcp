package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxAvailableNames = 50

// LibraryNotFoundError reports that a library name or identifier matched no
// configured Jellyfin library.
type LibraryNotFoundError struct {
	Target  string
	Message string
}

func (e *LibraryNotFoundError) Error() string { return e.Message }

// IsLibraryNotFoundError reports whether err is or wraps a *LibraryNotFoundError.
func IsLibraryNotFoundError(err error) bool {
	var target *LibraryNotFoundError
	return errors.As(err, &target)
}

// UserResolveErrorKind classifies a user name/ID resolution failure so callers
// can tailor recovery hints to the tools enabled on the active connection
// without mutating formatted error strings.
type UserResolveErrorKind int

const (
	UserResolveNotFound UserResolveErrorKind = iota + 1
	UserResolveExactAmbiguous
	UserResolveFoldAmbiguous
)

// UserResolveError is a structured user resolution failure returned by
// ResolveUser, ResolveUserID, ResolveUserWithName, and EffectiveUser*.
type UserResolveError struct {
	Kind   UserResolveErrorKind
	Detail string
}

func (e *UserResolveError) Error() string {
	return e.Format(true)
}

// Format renders the user resolution error with a recovery hint suited to
// whether jellyfin_users is available on the connection.
func (e *UserResolveError) Format(hasUsersTool bool) string {
	switch e.Kind {
	case UserResolveExactAmbiguous:
		if hasUsersTool {
			return e.Detail + "; use jellyfin_users action=list to get the exact user_id"
		}
		return e.Detail + "; pass the exact 32-character user_id"
	case UserResolveFoldAmbiguous:
		if hasUsersTool {
			return e.Detail + "; pass the exact user_id from jellyfin_users action=list"
		}
		return e.Detail + "; pass the exact case-matching username or 32-character user_id"
	default:
		if hasUsersTool {
			return e.Detail + "; use jellyfin_users action=list to find user IDs"
		}
		return e.Detail + "; omit user_id to query the connected account, or pass a valid username"
	}
}

// FormatUserResolveError formats err with recovery guidance tailored to whether
// jellyfin_users is enabled, or returns err.Error() when err is not a
// *UserResolveError.
func FormatUserResolveError(err error, hasUsersTool bool) string {
	if err == nil {
		return ""
	}
	var uErr *UserResolveError
	if errors.As(err, &uErr) {
		return uErr.Format(hasUsersTool)
	}
	return err.Error()
}

// UserResolveErrResult formats a user resolution error as an MCP tool error,
// tailoring its recovery hint to whether jellyfin_users is enabled.
func UserResolveErrResult(err error, hasUsersTool bool) *mcp.CallToolResult {
	var uErr *UserResolveError
	if errors.As(err, &uErr) {
		return ResolveErrResult(errors.New(uErr.Format(hasUsersTool)))
	}
	return ResolveErrResult(err)
}

// IsJellyfinID reports whether s is a 32-hex-digit Jellyfin GUID or a
// canonical 36-character dashed UUID (8-4-4-4-12).
func IsJellyfinID(s string) bool {
	trimmed := strings.TrimSpace(s)
	switch len(trimmed) {
	case 32:
		return isHexASCII(trimmed)
	case 36:
		if trimmed[8] != '-' || trimmed[13] != '-' || trimmed[18] != '-' || trimmed[23] != '-' {
			return false
		}
		return isHexASCII(trimmed[0:8]) &&
			isHexASCII(trimmed[9:13]) &&
			isHexASCII(trimmed[14:18]) &&
			isHexASCII(trimmed[19:23]) &&
			isHexASCII(trimmed[24:36])
	default:
		return false
	}
}

func isHexASCII(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func shouldPropagateResolveErr(ctx context.Context, err error, allowedStatuses ...int) bool {
	if err == nil {
		return false
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return !slices.Contains(allowedStatuses, apiErr.StatusCode)
	}
	var noResp noResponseError
	var netErr net.Error
	var synErr *json.SyntaxError
	return errors.As(err, &noResp) || errors.As(err, &netErr) || errors.As(err, &synErr)
}

func formatAvailableNames(names []string) string {
	if len(names) <= maxAvailableNames {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(names[:maxAvailableNames], ", "), len(names)-maxAvailableNames)
}

// fetchVirtualFoldersOrUserViews reads /Library/VirtualFolders and falls back
// to /UserViews when a non-admin token receives HTTP 403.
func fetchVirtualFoldersOrUserViews(ctx context.Context, client Client) ([]map[string]any, error) {
	var libs []map[string]any
	err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs)
	if err == nil {
		return libs, nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == 403 {
		if uid, uErr := client.GetUserID(ctx); uErr == nil && strings.TrimSpace(uid) != "" {
			var views map[string]any
			if vErr := client.Get(ctx, "/UserViews", url.Values{"userId": {uid}}, &views); vErr == nil && views != nil {
				rawItems := ToSlice(views["Items"])
				mapped := make([]map[string]any, 0, len(rawItems))
				for _, raw := range rawItems {
					if m := ToMap(raw); m != nil {
						id := GetString(m, "Id")
						if id == "" {
							id = GetString(m, "ItemId")
						}
						mapped = append(mapped, map[string]any{
							"ItemId": id,
							"Name":   GetString(m, "Name"),
						})
					}
				}
				return mapped, nil
			}
		}
		return nil, err
	}
	if shouldPropagateResolveErr(ctx, err) {
		return nil, err
	}
	return nil, nil
}

// ResolveLibraryID resolves a library name or ID to its Jellyfin ItemId.
// Standard 32-hex GUIDs return immediately with no network request; callers
// that accept 32-hex parent_id values verify them via VerifyParentID.
// When the server explicitly returns zero libraries, non-ID names return an
// error instead of passing raw text through as an ID.
func ResolveLibraryID(ctx context.Context, client Client, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || IsJellyfinID(trimmed) {
		return trimmed, nil
	}
	libs, err := fetchVirtualFoldersOrUserViews(ctx, client)
	if err != nil {
		return "", err
	}
	if libs == nil {
		return trimmed, nil
	}
	if len(libs) == 0 {
		return "", &LibraryNotFoundError{
			Target:  trimmed,
			Message: fmt.Sprintf("no library matches '%s' because no libraries are configured on this server", trimmed),
		}
	}
	return matchLibrary(trimmed, libs)
}

// ResolveLibraryIDs resolves a slice of library names or IDs to their Jellyfin ItemIds,
// fetching /Library/VirtualFolders (or /UserViews on HTTP 403) once so callers
// also receive the ID-to-Name map for human-readable confirmation prompts.
func ResolveLibraryIDs(ctx context.Context, client Client, raws []string) ([]string, map[string]string, error) {
	if len(raws) == 0 {
		return nil, nil, nil
	}
	libs, err := fetchVirtualFoldersOrUserViews(ctx, client)
	if err != nil {
		return nil, nil, err
	}
	if libs == nil {
		out := make([]string, len(raws))
		copy(out, raws)
		return out, nil, nil
	}
	if len(libs) == 0 {
		for _, raw := range raws {
			trimmed := strings.TrimSpace(raw)
			if trimmed != "" && !IsJellyfinID(trimmed) {
				return nil, nil, &LibraryNotFoundError{
					Target:  trimmed,
					Message: fmt.Sprintf("no library matches '%s' because no libraries are configured on this server", trimmed),
				}
			}
		}
		out := make([]string, len(raws))
		copy(out, raws)
		return out, nil, nil
	}
	namesByID := make(map[string]string, len(libs)*2)
	for _, lib := range libs {
		id := GetString(lib, "ItemId")
		name := GetString(lib, "Name")
		if id != "" && name != "" {
			namesByID[id] = name
			namesByID[NormalizeID(id)] = name
		}
	}
	out := make([]string, 0, len(raws))
	for _, raw := range raws {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if IsJellyfinID(trimmed) {
			out = append(out, trimmed)
			continue
		}
		id, err := matchLibrary(trimmed, libs)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, id)
	}
	return out, namesByID, nil
}

// VerifyParentID verifies that a 32-hex or dashed UUID parent_id exists as a
// top-level library or /Items/{id} entry, returning its canonical ID and name.
func VerifyParentID(ctx context.Context, client Client, userID, raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	libs, err := fetchVirtualFoldersOrUserViews(ctx, client)
	if err != nil {
		return "", "", err
	}
	if len(libs) == 0 {
		return trimmed, "", nil
	}
	norm := NormalizeID(trimmed)
	var avail []string
	for _, lib := range libs {
		id := GetString(lib, "ItemId")
		name := GetString(lib, "Name")
		if name != "" && id != "" {
			avail = append(avail, fmt.Sprintf("'%s' (%s)", name, id))
		} else if name != "" {
			avail = append(avail, name)
		}
		if id != "" && (id == trimmed || NormalizeID(id) == norm) {
			return id, name, nil
		}
	}
	params := url.Values{}
	if strings.TrimSpace(userID) != "" {
		params.Set("UserId", strings.TrimSpace(userID))
	}
	var item map[string]any
	if getErr := client.Get(ctx, "/Items/"+SanitizeID(trimmed), params, &item); getErr != nil {
		var apiErr *APIError
		if (errors.As(getErr, &apiErr) && (apiErr.StatusCode == 400 || apiErr.StatusCode == 404)) ||
			strings.Contains(getErr.Error(), "API error 400") || strings.Contains(getErr.Error(), "API error 404") {
			if len(avail) > 0 {
				return "", "", fmt.Errorf("no library or folder has ID '%s' (available libraries: %s); pass a valid library name or folder ID", trimmed, strings.Join(avail, ", "))
			}
			return "", "", fmt.Errorf("no library or folder has ID '%s'; pass a valid library name or folder ID", trimmed)
		}
		if shouldPropagateResolveErr(ctx, getErr) {
			return "", "", getErr
		}
		return trimmed, "", nil
	}
	if len(item) == 0 {
		return trimmed, "", nil
	}
	if gotID := GetString(item, "Id"); gotID != "" {
		return gotID, GetString(item, "Name"), nil
	}
	return trimmed, GetString(item, "Name"), nil
}

// ResolveStrictLibraryIDs resolves and validates every entry in raws (including
// 32-hex GUIDs) against /Library/VirtualFolders, returning the deduplicated
// canonical library ItemIds, an ID-to-Name map, and all server library ItemIds.
func ResolveStrictLibraryIDs(ctx context.Context, client Client, raws []string) ([]string, map[string]string, []string, error) {
	var libs []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err != nil {
		return nil, nil, nil, fmt.Errorf("could not list libraries to verify folder IDs: %w", err)
	}
	if len(libs) == 0 {
		return nil, nil, nil, fmt.Errorf("could not verify folder IDs because the server returned no libraries")
	}
	namesByID := make(map[string]string, len(libs)*2)
	allLibIDs := make([]string, 0, len(libs))
	var availableWithIDs []string
	for _, lib := range libs {
		id := GetString(lib, "ItemId")
		name := GetString(lib, "Name")
		if id != "" {
			allLibIDs = append(allLibIDs, id)
		}
		if id != "" && name != "" {
			namesByID[id] = name
			namesByID[NormalizeID(id)] = name
			availableWithIDs = append(availableWithIDs, fmt.Sprintf("'%s' (%s)", name, id))
		}
	}
	out := make([]string, 0, len(raws))
	seen := make(map[string]bool, len(raws))
	for _, raw := range raws {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		id, err := matchLibrary(trimmed, libs)
		if err != nil {
			if len(availableWithIDs) > 0 && IsLibraryNotFoundError(err) {
				return nil, nil, nil, &LibraryNotFoundError{
					Target:  trimmed,
					Message: fmt.Sprintf("no library matches '%s' (available libraries: %s); pass a valid library name or ItemId from jellyfin_users action=get or jellyfin_library_manage action=list_folders", trimmed, strings.Join(availableWithIDs, ", ")),
				}
			}
			return nil, nil, nil, err
		}
		norm := NormalizeID(id)
		if !seen[norm] {
			seen[norm] = true
			out = append(out, id)
		}
	}
	return out, namesByID, allLibIDs, nil
}

// canonicalISO6392FastPath holds common canonical Jellyfin ThreeLetterISOLanguageName
// codes so valid 3-letter inputs skip an extra /Localization/Cultures round-trip,
// while language names, 2-letter codes, bibliographic aliases (such as "ger" or
// "fre"), rare codes, and invalid strings resolve against /Localization/Cultures.
var canonicalISO6392FastPath = map[string]bool{
	"afr": true, "amh": true, "ara": true, "ben": true, "bul": true, "cat": true,
	"ces": true, "cym": true, "dan": true, "deu": true, "ell": true, "eng": true,
	"epo": true, "est": true, "eus": true, "fas": true, "fil": true, "fin": true,
	"fra": true, "gle": true, "glg": true, "guj": true, "heb": true, "hin": true,
	"hrv": true, "hun": true, "hye": true, "ind": true, "isl": true, "ita": true,
	"jpn": true, "kan": true, "kat": true, "kor": true, "lat": true, "lav": true,
	"lit": true, "mal": true, "mar": true, "mkd": true, "msa": true, "mya": true,
	"nep": true, "nld": true, "nob": true, "nno": true, "nor": true, "pan": true,
	"pol": true, "por": true, "ron": true, "rus": true, "sin": true, "slk": true,
	"slv": true, "spa": true, "sqi": true, "srp": true, "swa": true, "swe": true,
	"tam": true, "tel": true, "tgl": true, "tha": true, "tur": true, "ukr": true,
	"und": true, "urd": true, "uzb": true, "vie": true, "zho": true, "zul": true,
}

// ResolveCultureISO6392 normalizes a language input (3-letter ISO 639-2 code,
// 2-letter ISO 639-1 code, or language name such as "English" or "Spanish") to
// Jellyfin's 3-letter ThreeLetterISOLanguageName from /Localization/Cultures.
func ResolveCultureISO6392(ctx context.Context, client Client, raw, fieldName string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	lower := strings.ToLower(trimmed)
	if len(lower) == 3 && canonicalISO6392FastPath[lower] {
		return lower, nil
	}
	var cultures []map[string]any
	if err := client.Get(ctx, "/Localization/Cultures", nil, &cultures); err != nil {
		return "", fmt.Errorf("could not load server cultures to validate %s: %w", fieldName, err)
	}
	for _, c := range cultures {
		three := strings.TrimSpace(GetString(c, "ThreeLetterISOLanguageName"))
		if three == "" {
			continue
		}
		if strings.EqualFold(three, trimmed) {
			return strings.ToLower(three), nil
		}
		for _, alt := range ToStringSlice(c["ThreeLetterISOLanguageNames"]) {
			if strings.EqualFold(strings.TrimSpace(alt), trimmed) {
				return strings.ToLower(three), nil
			}
		}
	}
	for _, c := range cultures {
		three := strings.TrimSpace(GetString(c, "ThreeLetterISOLanguageName"))
		if three == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(GetString(c, "TwoLetterISOLanguageName")), trimmed) {
			return strings.ToLower(three), nil
		}
	}
	for _, c := range cultures {
		three := strings.TrimSpace(GetString(c, "ThreeLetterISOLanguageName"))
		if three == "" {
			continue
		}
		for _, label := range []string{GetString(c, "DisplayName"), GetString(c, "Name")} {
			for _, part := range strings.Split(label, ";") {
				p := strings.ToLower(strings.TrimSpace(part))
				if p != "" && p == lower {
					return strings.ToLower(three), nil
				}
			}
		}
	}
	return "", fmt.Errorf("unknown language %q for %s; pass a 3-letter ISO 639-2 code or language name supported by Jellyfin (such as 'eng' for English, 'spa' for Spanish, 'fra' for French, 'deu' for German, or 'jpn' for Japanese)", trimmed, fieldName)
}

func matchLibrary(target string, libs []map[string]any) (string, error) {
	normTarget := NormalizeID(target)
	for _, lib := range libs {
		id := GetString(lib, "ItemId")
		if id != "" && (id == target || NormalizeID(id) == normTarget) {
			return id, nil
		}
	}

	var exactIDs []string
	var foldIDs []string
	var foldNames []string
	var available []string
	for _, lib := range libs {
		id := GetString(lib, "ItemId")
		name := GetString(lib, "Name")
		if name != "" {
			available = append(available, name)
		}
		if id == "" || name == "" {
			continue
		}
		if name == target {
			exactIDs = append(exactIDs, id)
		}
		if strings.EqualFold(name, target) {
			foldIDs = append(foldIDs, id)
			foldNames = append(foldNames, name)
		}
	}
	if len(exactIDs) == 1 {
		return exactIDs[0], nil
	}
	if len(exactIDs) > 1 {
		return "", fmt.Errorf("multiple libraries are named '%s'; pass the library's item_id", target)
	}
	if len(foldIDs) == 1 {
		return foldIDs[0], nil
	}
	if len(foldIDs) > 1 {
		return "", fmt.Errorf("library name '%s' matches multiple libraries (%s); pass the exact name or item_id", target, strings.Join(foldNames, ", "))
	}
	if len(available) > 0 {
		return "", &LibraryNotFoundError{
			Target:  target,
			Message: fmt.Sprintf("no library matches '%s' (available libraries: %s); pass a library name or item ID", target, formatAvailableNames(available)),
		}
	}
	return target, nil
}

func isSelfUserRef(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || strings.EqualFold(trimmed, "me") || strings.EqualFold(trimmed, "self")
}

// EffectiveUserID returns raw resolved via ResolveUserID when non-empty, or
// falls back to client.GetUserID when raw is empty, whitespace, "me", or "self".
func EffectiveUserID(ctx context.Context, client Client, raw string) (string, error) {
	if isSelfUserRef(raw) {
		return client.GetUserID(ctx)
	}
	return ResolveUserID(ctx, client, raw)
}

// EffectiveUserWithName resolves raw to a user ID and display name when non-empty,
// or returns the client's configured/connected user ID and cached username.
func EffectiveUserWithName(ctx context.Context, client Client, raw string) (string, string, error) {
	if isSelfUserRef(raw) {
		id, err := client.GetUserID(ctx)
		if err != nil {
			return "", "", err
		}
		return id, CallerUserName(client, id), nil
	}
	id, name, err := ResolveUserWithName(ctx, client, raw)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(name) == "" {
		name = id
	}
	return id, name, nil
}

// ResolveUserID resolves a username or user ID to a Jellyfin user ID, verifying
// 32-hex and UUID identifiers when user endpoints respond and returning an
// explicit permission error when a non-admin token cannot list users.
func ResolveUserID(ctx context.Context, client Client, raw string) (string, error) {
	id, _, err := ResolveUserWithName(ctx, client, raw)
	return id, err
}

// ResolveUserWithName resolves a username or user ID to its canonical Jellyfin
// user ID and display name (when available).
func ResolveUserWithName(ctx context.Context, client Client, raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	var users []map[string]any
	err := client.Get(ctx, "/Users", nil, &users)
	if err == nil && len(users) > 0 {
		u, matchErr := matchUser(trimmed, users)
		if matchErr != nil {
			return "", "", matchErr
		}
		if id := GetString(u, "Id"); id != "" {
			return id, GetString(u, "Name"), nil
		}
		return trimmed, GetString(u, "Name"), nil
	}
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 403 {
			if !IsJellyfinID(trimmed) {
				return "", "", fmt.Errorf("this token cannot list users to resolve '%s'; pass a 32-character user ID, or omit user_id to use the connected account", trimmed)
			}
			return verifyDirectUserID(ctx, client, trimmed)
		}
		if shouldPropagateResolveErr(ctx, err, 404) {
			return "", "", err
		}
		return trimmed, "", nil
	}
	if IsJellyfinID(trimmed) {
		return verifyDirectUserID(ctx, client, trimmed)
	}
	return trimmed, "", nil
}

func verifyDirectUserID(ctx context.Context, client Client, trimmed string) (string, string, error) {
	var u map[string]any
	getErr := client.Get(ctx, "/Users/"+SanitizeID(trimmed), nil, &u)
	if getErr == nil {
		if len(u) > 0 {
			if uid := GetString(u, "Id"); uid != "" {
				return uid, GetString(u, "Name"), nil
			}
			return trimmed, GetString(u, "Name"), nil
		}
		return trimmed, "", nil
	}
	var apiErr *APIError
	if errors.As(getErr, &apiErr) {
		switch apiErr.StatusCode {
		case 400, 404:
			return "", "", &UserResolveError{Kind: UserResolveNotFound, Detail: fmt.Sprintf("no user has ID '%s'", trimmed)}
		case 403:
			return "", "", fmt.Errorf("this token cannot access user ID '%s' (HTTP 403); omit user_id to use the connected account", trimmed)
		}
	}
	if shouldPropagateResolveErr(ctx, getErr) {
		return "", "", getErr
	}
	return trimmed, "", nil
}

// ResolveUser looks up a user by ID or username, returning their canonical ID,
// display name, and raw user object. For 32-hex GUIDs it queries GET /Users/{id}
// directly; for usernames it queries GET /Users first (avoiding a guaranteed 400
// on /Users/{username}) and falls back to GET /Users/{raw} only when /Users is
// unavailable or empty.
func ResolveUser(ctx context.Context, client Client, raw string) (id string, name string, user map[string]any, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil, fmt.Errorf("user_id is required")
	}

	if !IsJellyfinID(trimmed) {
		var users []map[string]any
		listErr := client.Get(ctx, "/Users", nil, &users)
		if listErr == nil && len(users) > 0 {
			matched, matchErr := matchUser(trimmed, users)
			if matchErr != nil {
				return "", "", nil, matchErr
			}
			uid := GetString(matched, "Id")
			if uid == "" {
				uid = trimmed
			}
			return uid, GetString(matched, "Name"), matched, nil
		}
		var listAPIErr *APIError
		if errors.As(listErr, &listAPIErr) && listAPIErr.StatusCode == 403 {
			return "", "", nil, fmt.Errorf("this token cannot list users to resolve '%s'; pass a 32-character user ID, or omit user_id to use the connected account", trimmed)
		}
		if shouldPropagateResolveErr(ctx, listErr, 400, 404) {
			return "", "", nil, listErr
		}
	}

	var u map[string]any
	getErr := client.Get(ctx, fmt.Sprintf("/Users/%s", SanitizeID(trimmed)), nil, &u)
	if getErr == nil && len(u) > 0 {
		uid := GetString(u, "Id")
		if uid == "" {
			uid = trimmed
		}
		return uid, GetString(u, "Name"), u, nil
	}
	if getErr != nil {
		var apiErr *APIError
		if !errors.As(getErr, &apiErr) || (apiErr.StatusCode != 404 && apiErr.StatusCode != 400) {
			return "", "", nil, getErr
		}
		if IsJellyfinID(trimmed) {
			return "", "", nil, &UserResolveError{Kind: UserResolveNotFound, Detail: fmt.Sprintf("no user has ID '%s'", trimmed)}
		}
		return "", "", nil, &UserResolveError{Kind: UserResolveNotFound, Detail: fmt.Sprintf("no user named '%s'", trimmed)}
	}
	return trimmed, "", map[string]any{}, nil
}

func matchUser(target string, users []map[string]any) (map[string]any, error) {
	normTarget := NormalizeID(target)
	for _, u := range users {
		id := GetString(u, "Id")
		if id != "" && (id == target || NormalizeID(id) == normTarget) {
			return u, nil
		}
	}

	var exact []map[string]any
	var fold []map[string]any
	var foldNames []string
	var available []string
	for _, u := range users {
		name := GetString(u, "Name")
		if name == "" {
			continue
		}
		available = append(available, name)
		if name == target {
			exact = append(exact, u)
		}
		if strings.EqualFold(name, target) {
			fold = append(fold, u)
			foldNames = append(foldNames, name)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return nil, &UserResolveError{Kind: UserResolveExactAmbiguous, Detail: fmt.Sprintf("multiple users are named '%s'", target)}
	}
	if len(fold) == 1 {
		return fold[0], nil
	}
	if len(fold) > 1 {
		return nil, &UserResolveError{Kind: UserResolveFoldAmbiguous, Detail: fmt.Sprintf("username '%s' matches multiple users (%s)", target, strings.Join(foldNames, ", "))}
	}
	notFoundPrefix := fmt.Sprintf("no user named '%s'", target)
	if IsJellyfinID(target) {
		notFoundPrefix = fmt.Sprintf("no user has ID '%s'", target)
	}
	if len(available) > 0 {
		return nil, &UserResolveError{Kind: UserResolveNotFound, Detail: fmt.Sprintf("%s (available users: %s)", notFoundPrefix, formatAvailableNames(available))}
	}
	return nil, &UserResolveError{Kind: UserResolveNotFound, Detail: notFoundPrefix}
}

// ResolveErrResult formats an error from a Resolve* helper as an MCP tool error.
// Transport and API errors keep the standard "Jellyfin error: ..." prefix, while
// user-facing name/ID resolution errors are formatted as capitalized sentences.
func ResolveErrResult(err error) *mcp.CallToolResult {
	var apiErr *APIError
	var noResp noResponseError
	var netErr net.Error
	var synErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &apiErr) ||
		errors.As(err, &noResp) ||
		errors.As(err, &netErr) ||
		errors.As(err, &synErr) ||
		errors.As(err, &typeErr) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) {
		return ErrResult("Jellyfin error: %v", err)
	}
	msg := err.Error()
	if msg != "" && msg[0] >= 'a' && msg[0] <= 'z' {
		msg = strings.ToUpper(msg[:1]) + msg[1:]
	}
	if msg != "" && !strings.HasSuffix(msg, ".") {
		msg += "."
	}
	return ErrResult("%s", msg)
}
