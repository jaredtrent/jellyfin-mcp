package tools

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func RegisterAdminBackendTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	registerPluginsTool(server, client, enabled)
	registerServerManageTool(server, client, enabled)
	registerDevicesTool(server, client, enabled)
}

func activeSessionNote(ctx context.Context, client jf.Client) string {
	var sessions []map[string]any
	if err := client.Get(ctx, "/Sessions", nil, &sessions); err != nil || len(sessions) == 0 {
		return ""
	}
	playing := 0
	for _, s := range sessions {
		if jf.ToMap(s["NowPlayingItem"]) != nil {
			playing++
		}
	}
	if playing > 0 {
		return fmt.Sprintf(" Active sessions right now: %d (%d actively playing media).", len(sessions), playing)
	}
	return fmt.Sprintf(" Connected sessions right now: %d (0 playing media).", len(sessions))
}

func adminRestartGuidance(ctx context.Context) string {
	if jf.DestructiveDisabled(ctx) {
		return "Restart Jellyfin from the Dashboard or server host to apply (--disable-destructive refuses jellyfin_server action='restart' on this connection)."
	}
	return "Call jellyfin_server action='restart' to apply."
}

func verifyPersistedConfigPatch(ctx context.Context, client jf.Client, endpoint string, merged map[string]any) string {
	var saved map[string]any
	if err := client.Get(ctx, endpoint, nil, &saved); err == nil && len(saved) > 0 {
		if remaining := jf.DiffConfig(saved, merged); len(remaining) > 0 {
			droppedKeys := make([]string, len(remaining))
			for i, r := range remaining {
				droppedKeys[i] = r.Key
			}
			return fmt.Sprintf(" Warning: %s did not persist on readback.", strings.Join(droppedKeys, ", "))
		}
	}
	return ""
}

func triggerFieldString(m map[string]any, key string) string {
	for k, v := range m {
		if strings.EqualFold(k, key) {
			if s, ok := v.(string); ok {
				return s
			}
			return fmt.Sprintf("%v", v)
		}
	}
	return ""
}

func strictInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) && n == math.Trunc(n) {
			return int64(n), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func suggestClosestStrings(query string, candidates []string, maxOut int) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || len(candidates) == 0 {
		return nil
	}
	type scored struct {
		val  string
		dist int
	}
	var matches []scored
	for _, c := range candidates {
		cl := strings.ToLower(strings.TrimSpace(c))
		if cl == "" {
			continue
		}
		d := jf.LevenshteinDistance(q, cl)
		if (strings.Contains(cl, q) || strings.Contains(q, cl)) && d > 1 {
			d = 1
		}
		if d <= max(3, len([]rune(q))/2) {
			matches = append(matches, scored{val: fmt.Sprintf("'%s'", c), dist: d})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].dist != matches[j].dist {
			return matches[i].dist < matches[j].dist
		}
		return matches[i].val < matches[j].val
	})
	if len(matches) > maxOut {
		matches = matches[:maxOut]
	}
	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = m.val
	}
	return out
}

func compareDotVersions(a, b string) int {
	pa := parseVersionSegments(a)
	pb := parseVersionSegments(b)
	n := max(len(pa), len(pb))
	for i := range n {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}
	return 0
}

func parseVersionSegments(s string) []int {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), "v"), "V"))
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ".")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		digits := 0
		for digits < len(part) && part[digits] >= '0' && part[digits] <= '9' {
			digits++
		}
		if digits == 0 {
			out = append(out, 0)
			continue
		}
		val, err := strconv.Atoi(part[:digits])
		if err != nil {
			val = 0
		}
		out = append(out, val)
	}
	return out
}

func isABICompatible(targetABI, serverVersion string) bool {
	if strings.TrimSpace(targetABI) == "" || strings.TrimSpace(serverVersion) == "" {
		return true
	}
	return compareDotVersions(targetABI, serverVersion) <= 0
}

func sanitizeRepoURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return jf.SanitizeURLCredentials(trimmed)
	}
	return trimmed
}

func sanitizeRepoListURLs(repos any) {
	slice, ok := jf.AsSlice(repos)
	if !ok {
		return
	}
	for _, item := range slice {
		m := jf.ToMap(item)
		if m == nil {
			continue
		}
		for k, v := range m {
			if strings.EqualFold(k, "Url") {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					m[k] = sanitizeRepoURL(s)
				}
			}
		}
	}
}

func isOfficialJellyfinRepoURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return strings.EqualFold(strings.TrimSuffix(strings.TrimRight(u.Hostname(), "."), "."), "repo.jellyfin.org")
}

func matchesURLOrNameFilter(rawURL, name, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" {
		return true
	}
	u, n := strings.ToLower(strings.TrimSpace(rawURL)), strings.ToLower(strings.TrimSpace(name))
	return u == f || n == f || (u != "" && strings.Contains(u, f)) || (n != "" && strings.Contains(n, f))
}

func validateAndNormalizeRepos(raw []map[string]any) ([]jf.PluginRepoEntry, *mcp.CallToolResult) {
	seenURLs := make(map[string]int, len(raw))
	out := make([]jf.PluginRepoEntry, 0, len(raw))
	for i, m := range raw {
		if m == nil {
			return nil, jf.ErrResult("repos[%d] must be a JSON object with {\"Name\": \"...\", \"Url\": \"https://...\", \"Enabled\": true}; nothing changed.", i)
		}
		var name, rawURL string
		enabled := true
		for k, v := range m {
			switch {
			case strings.EqualFold(k, "Name"):
				s, ok := v.(string)
				if !ok {
					return nil, jf.ErrResult("repos[%d].Name must be a string; nothing changed.", i)
				}
				name = strings.TrimSpace(s)
			case strings.EqualFold(k, "Url"):
				s, ok := v.(string)
				if !ok {
					return nil, jf.ErrResult("repos[%d].Url must be an http or https URL string; nothing changed.", i)
				}
				rawURL = strings.TrimSpace(s)
			case strings.EqualFold(k, "Enabled"):
				b, ok := v.(bool)
				if !ok {
					return nil, jf.ErrResult("repos[%d].Enabled must be a boolean (true or false); nothing changed.", i)
				}
				enabled = b
			default:
				return nil, jf.ErrResult("repos[%d] has unknown field %q (valid fields: Name, Url, Enabled); nothing changed.", i, k)
			}
		}
		if rawURL == "" {
			return nil, jf.ErrResult("repos[%d].Url is required and must be a non-empty http or https URL; nothing changed.", i)
		}
		validatedURL, err := jf.ValidateExternalHTTPURL(rawURL, fmt.Sprintf("repos[%d].Url", i))
		if err != nil {
			return nil, jf.ErrResult("repos[%d].Url %q is invalid (%s); nothing changed.", i, rawURL, err)
		}
		uKey := strings.ToLower(validatedURL)
		if prevIdx, dup := seenURLs[uKey]; dup {
			return nil, jf.ErrResult("repos[%d].Url %q duplicates repos[%d]; each repository URL must be unique, nothing changed.", i, validatedURL, prevIdx)
		}
		seenURLs[uKey] = i
		if name == "" {
			if parsed, _ := url.Parse(validatedURL); parsed != nil {
				name = parsed.Host
			}
		}
		out = append(out, jf.PluginRepoEntry{Name: name, URL: validatedURL, Enabled: enabled})
	}
	return out, nil
}

func repoEnabled(m map[string]any) bool {
	for k, v := range m {
		if strings.EqualFold(k, "Enabled") {
			if b, ok := v.(bool); ok {
				return b
			}
		}
	}
	return true
}

func reposEqual(current []map[string]any, next []any) bool {
	if len(current) != len(next) {
		return false
	}
	for i, cur := range current {
		m := jf.ToMap(next[i])
		if m == nil || triggerFieldString(cur, "Name") != triggerFieldString(m, "Name") || triggerFieldString(cur, "Url") != triggerFieldString(m, "Url") || repoEnabled(cur) != repoEnabled(m) {
			return false
		}
	}
	return true
}

func formatRepoEntry(m map[string]any) string {
	name, repoURL := triggerFieldString(m, "Name"), sanitizeRepoURL(triggerFieldString(m, "Url"))
	switch {
	case name != "" && repoURL != "":
		return fmt.Sprintf("'%s' (%s)", name, repoURL)
	case repoURL != "":
		return fmt.Sprintf("'%s'", repoURL)
	case name != "":
		return fmt.Sprintf("'%s'", name)
	default:
		return "(unnamed repository)"
	}
}

func hasOfficialRepo(repos []map[string]any) bool {
	for _, m := range repos {
		if isOfficialJellyfinRepoURL(triggerFieldString(m, "Url")) {
			return true
		}
	}
	return false
}

func indexReposByURL(repos []map[string]any) map[string]map[string]any {
	byURL := make(map[string]map[string]any, len(repos))
	for _, m := range repos {
		if u := strings.ToLower(strings.TrimSpace(triggerFieldString(m, "Url"))); u != "" {
			byURL[u] = m
		}
	}
	return byURL
}

func formatRepoWarning(current []map[string]any, next []any) string {
	hadOfficial := hasOfficialRepo(current)
	if len(next) == 0 {
		officialWarn := ""
		if hadOfficial {
			officialWarn = " Warning: this removes the official Jellyfin repository (repo.jellyfin.org)."
		}
		return "Remove all configured plugin repositories? You cannot browse or install plugin packages until a repository is added, while already-installed plugins stay installed and stop receiving catalog updates." + officialWarn
	}
	nextMaps, nextLabels := make([]map[string]any, 0, len(next)), make([]string, 0, len(next))
	for _, raw := range next {
		if m := jf.ToMap(raw); m != nil {
			nextMaps = append(nextMaps, m)
			nextLabels = append(nextLabels, formatRepoEntry(m))
		}
	}
	if len(current) == 0 {
		return fmt.Sprintf("Set plugin repositories to %s? Add only repositories you trust, because plugins run third-party code on the Jellyfin server.", strings.Join(nextLabels, ", "))
	}
	curByURL, nextByURL := indexReposByURL(current), indexReposByURL(nextMaps)
	var added, removed, toggled, renamed []string
	hasDisabled := false
	for _, m := range nextMaps {
		u := strings.ToLower(strings.TrimSpace(triggerFieldString(m, "Url")))
		if u == "" {
			continue
		}
		cur, exists := curByURL[u]
		if !exists {
			lbl := formatRepoEntry(m)
			if !repoEnabled(m) {
				lbl += " [Enabled=false]"
			}
			added = append(added, lbl)
			continue
		}
		if curEn, nextEn := repoEnabled(cur), repoEnabled(m); curEn != nextEn {
			if nextEn {
				toggled = append(toggled, "turn on "+formatRepoEntry(m)+" (Enabled: false -> true)")
			} else {
				toggled = append(toggled, "disable "+formatRepoEntry(m)+" (Enabled: true -> false)")
				hasDisabled = true
			}
		}
		if curName, nextName := triggerFieldString(cur, "Name"), triggerFieldString(m, "Name"); curName != nextName {
			renamed = append(renamed, fmt.Sprintf("rename '%s' -> '%s' (%s)", curName, nextName, sanitizeRepoURL(triggerFieldString(m, "Url"))))
		}
	}
	for _, m := range current {
		if u := strings.ToLower(strings.TrimSpace(triggerFieldString(m, "Url"))); u != "" && nextByURL[u] == nil {
			removed = append(removed, formatRepoEntry(m))
		}
	}
	var details []string
	if len(added) > 0 {
		details = append(details, "add "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		details = append(details, "remove "+strings.Join(removed, ", "))
	}
	if len(toggled) > 0 {
		details = append(details, strings.Join(toggled, ", "))
	}
	if len(renamed) > 0 {
		details = append(details, strings.Join(renamed, ", "))
	}
	if len(details) == 0 {
		details = append(details, "reorder "+strings.Join(nextLabels, ", "))
	}
	var notes []string
	if hadOfficial && !hasOfficialRepo(nextMaps) {
		notes = append(notes, "Warning: this removes the official Jellyfin plugin repository (repo.jellyfin.org).")
	}
	if len(removed) > 0 || hasDisabled {
		notes = append(notes, "Already-installed plugins from removed or disabled repositories stay installed and stop receiving catalog updates.")
	}
	if len(added) > 0 {
		notes = append(notes, "Add only repositories you trust, because plugins run third-party code on the Jellyfin server.")
	}
	noteSuffix := ""
	if len(notes) > 0 {
		noteSuffix = " " + strings.Join(notes, " ")
	}
	return fmt.Sprintf("Update plugin repositories (%s)?%s", strings.Join(details, "; "), noteSuffix)
}
