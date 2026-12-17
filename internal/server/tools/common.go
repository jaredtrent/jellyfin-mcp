package tools

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func plural(n int, singular, pluralForm string) string {
	if n == 1 {
		return singular
	}
	return pluralForm
}

// truncateAtWord collapses runs of whitespace in s and shortens it to at most
// maxRunes runes, breaking at the last space in the second half of the prefix
// when present and appending "...".
func truncateAtWord(s string, maxRunes int) string {
	collapsed := strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if collapsed == "" || maxRunes <= 3 {
		return collapsed
	}
	runes := []rune(collapsed)
	if len(runes) <= maxRunes {
		return collapsed
	}
	cut := runes[:maxRunes-3]
	for i := len(cut) - 1; i >= len(cut)/2; i-- {
		if cut[i] == ' ' {
			cut = cut[:i]
			break
		}
	}
	return strings.TrimRight(string(cut), " ,;:") + "..."
}

// normalizeSortOrder normalizes raw ("asc", "ascending", "desc", "descending",
// case-insensitively) to Jellyfin's canonical "Ascending" or "Descending",
// returning ("", true) when raw is empty or whitespace and ("", false) when raw
// is unrecognized.
func normalizeSortOrder(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "asc", "ascending":
		return "Ascending", true
	case "desc", "descending":
		return "Descending", true
	default:
		return "", false
	}
}

// resolveTargetUser resolves raw (or the connected account when raw is empty,
// "me", or "self") to a canonical user ID and non-empty display label.
func resolveTargetUser(ctx context.Context, client jf.Client, raw string) (string, string, error) {
	id, name, err := jf.EffectiveUserWithName(ctx, client, raw)
	if err != nil {
		return "", "", err
	}
	label := strings.TrimSpace(name)
	if label == "" {
		label = strings.TrimSpace(raw)
	}
	if label == "" {
		label = id
	}
	if label == "" {
		label = "connected user"
	}
	return id, label, nil
}

// resolveLibraryOrParent resolves raw (a library name or 32-hex/UUID parent ID)
// to its canonical Jellyfin ItemId and human-readable display name (when known).
func resolveLibraryOrParent(ctx context.Context, client jf.Client, userID, raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	if jf.IsJellyfinID(trimmed) {
		return jf.VerifyParentID(ctx, client, userID, trimmed)
	}
	ids, namesByID, err := jf.ResolveLibraryIDs(ctx, client, []string{trimmed})
	if err != nil || len(ids) == 0 {
		return "", "", err
	}
	id := ids[0]
	name := namesByID[id]
	if name == "" {
		name = namesByID[jf.NormalizeID(id)]
	}
	return id, name, nil
}

// typedGateOutcome adapts a ConfirmationGate or DestructiveGate result for a
// tool that declares an OutputSchema. When gated is false, the gate passed and
// the caller proceeds. When passthrough is non-nil (an IsError refusal or a
// form-elicitation InputRequests frame), the caller returns (passthrough, nil, nil).
// Otherwise the caller returns (nil, &Out{...}, nil) populated with status
// ("confirmation_required" or "declined") and msg so StructuredContent and
// Content[0].Text match instead of emitting a zero-valued {}.
func typedGateOutcome(res *mcp.CallToolResult) (passthrough *mcp.CallToolResult, gated bool, status, msg string) {
	if res == nil {
		return nil, false, "", ""
	}
	if res.IsError || len(res.InputRequests) > 0 {
		return res, true, "", ""
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			msg += tc.Text
		}
	}
	status = "confirmation_required"
	if msg == jf.DeclinedText {
		status = "declined"
	}
	return nil, true, status, msg
}
