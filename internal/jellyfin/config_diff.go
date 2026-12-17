package jellyfin

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
)

// ConfigChange describes one configuration field added or modified by a merge.
type ConfigChange struct {
	Key    string
	Old    any
	New    any
	HasOld bool
}

// AsConfigMap returns v as a JSON object map when v is a non-nil one.
func AsConfigMap(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok && m != nil
}

// AsSlice returns v as a JSON array slice when v is one, preserving empty non-nil slices.
func AsSlice(v any) ([]any, bool) {
	if v == nil {
		return nil, false
	}
	if s, ok := v.([]any); ok {
		if s == nil {
			return nil, false
		}
		return s, true
	}
	if ms, ok := v.([]map[string]any); ok {
		if ms == nil {
			return nil, false
		}
		out := make([]any, len(ms))
		for i, m := range ms {
			out[i] = m
		}
		return out, true
	}
	return nil, false
}

// AsObjectSlice returns v as a JSON array of non-nil object maps when v is one,
// preserving empty non-nil slices.
func AsObjectSlice(v any) ([]any, bool) {
	s, ok := AsSlice(v)
	if !ok {
		return nil, false
	}
	for _, item := range s {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			return nil, false
		}
	}
	return s, true
}

// MergeConfig returns a copy of base with patch applied on top of it.
// Keys in patch match existing keys in base case-insensitively so canonical
// PascalCase property names from Jellyfin are preserved, and nested non-empty
// object maps are merged recursively.
func MergeConfig(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for k, v := range base {
		out[k] = cloneConfigValue(v)
	}
	for _, pk := range sortedMapKeys(patch) {
		pv := patch[pk]
		targetKey := matchingConfigKey(out, pk)
		if existingMap, ok := out[targetKey].(map[string]any); ok {
			if patchMap, pok := pv.(map[string]any); pok && len(patchMap) > 0 {
				out[targetKey] = MergeConfig(existingMap, patchMap)
				continue
			}
		}
		out[targetKey] = cloneConfigValue(pv)
	}
	return out
}

// MergeLibraryOptions merges a LibraryOptions patch onto base like MergeConfig,
// additionally merging TypeOptions entries by their Type field (case-insensitively)
// so updating one item type (such as "Season") preserves sibling TypeOptions
// entries (such as "Series" and "Episode"). Passing an empty TypeOptions array
// ([]any{}) clears TypeOptions. It returns the merged map and the preserved
// sibling Type names when TypeOptions was merged by Type.
func MergeLibraryOptions(base, patch map[string]any) (map[string]any, []string) {
	merged := MergeConfig(base, patch)
	var patchTypeKey string
	for k := range patch {
		if strings.EqualFold(k, "TypeOptions") {
			patchTypeKey = k
			break
		}
	}
	if patchTypeKey == "" {
		return merged, nil
	}
	patchSlice, okPatch := AsObjectSlice(patch[patchTypeKey])
	if !okPatch || len(patchSlice) == 0 {
		return merged, nil
	}
	baseTypeKey := matchingConfigKey(base, "TypeOptions")
	baseSlice, okBase := AsObjectSlice(base[baseTypeKey])
	if !okBase || len(baseSlice) == 0 {
		return merged, nil
	}

	extractType := func(m map[string]any) string {
		for k, v := range m {
			if strings.EqualFold(k, "Type") {
				if s, ok := v.(string); ok {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}

	patchByType := make(map[string]map[string]any, len(patchSlice))
	var patchOrder []string
	for _, raw := range patchSlice {
		pm := ToMap(raw)
		tName := extractType(pm)
		if tName == "" {
			return merged, nil
		}
		lower := strings.ToLower(tName)
		if _, seen := patchByType[lower]; !seen {
			patchOrder = append(patchOrder, lower)
		}
		patchByType[lower] = pm
	}

	outSlice := make([]any, 0, len(baseSlice)+len(patchSlice))
	matchedPatch := make(map[string]bool, len(patchSlice))
	var preserved []string
	for _, raw := range baseSlice {
		bm := ToMap(raw)
		tName := extractType(bm)
		lower := strings.ToLower(tName)
		if pm, hasPatch := patchByType[lower]; hasPatch && tName != "" {
			matchedPatch[lower] = true
			outSlice = append(outSlice, MergeConfig(bm, pm))
		} else {
			outSlice = append(outSlice, cloneConfigValue(bm))
			if tName != "" {
				preserved = append(preserved, tName)
			}
		}
	}
	for _, lower := range patchOrder {
		if !matchedPatch[lower] {
			outSlice = append(outSlice, cloneConfigValue(patchByType[lower]))
		}
	}
	targetTypeKey := matchingConfigKey(merged, "TypeOptions")
	merged[targetTypeKey] = outSlice
	return merged, preserved
}

func matchingConfigKey(m map[string]any, key string) string {
	if _, exact := m[key]; exact {
		return key
	}
	var matches []string
	for existing := range m {
		if strings.EqualFold(existing, key) {
			matches = append(matches, existing)
		}
	}
	if len(matches) > 0 {
		sort.Strings(matches)
		return matches[0]
	}
	return key
}

func cloneConfigValue(v any) any {
	switch val := v.(type) {
	case map[string]any:
		cp := make(map[string]any, len(val))
		for k, item := range val {
			cp[k] = cloneConfigValue(item)
		}
		return cp
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = cloneConfigValue(item)
		}
		return cp
	default:
		return v
	}
}

// DiffConfig returns the sorted list of fields that differ between base and merged.
// When base is empty, every field in merged is reported with HasOld=false.
func DiffConfig(base, merged map[string]any) []ConfigChange {
	if len(base) == 0 {
		keys := sortedMapKeys(merged)
		changes := make([]ConfigChange, 0, len(keys))
		for _, k := range keys {
			changes = append(changes, ConfigChange{Key: k, New: merged[k], HasOld: false})
		}
		return changes
	}
	return diffNestedConfig("", base, merged)
}

func diffNestedConfig(prefix string, base, merged map[string]any) []ConfigChange {
	seen := make(map[string]bool, len(base)+len(merged))
	for k := range base {
		seen[k] = true
	}
	for k := range merged {
		seen[k] = true
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var changes []ConfigChange
	for _, k := range keys {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		oldVal, hasOld := base[k]
		newVal, hasNew := merged[k]
		if !hasNew || configValuesEqual(oldVal, newVal) {
			continue
		}
		if hasOld {
			oldMap, okOld := oldVal.(map[string]any)
			newMap, okNew := newVal.(map[string]any)
			if okOld && okNew && len(newMap) > 0 {
				changes = append(changes, diffNestedConfig(fullKey, oldMap, newMap)...)
				continue
			}
		}
		changes = append(changes, ConfigChange{
			Key:    fullKey,
			Old:    oldVal,
			New:    newVal,
			HasOld: hasOld,
		})
	}
	return changes
}

func configValuesEqual(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	aj, errA := json.Marshal(a)
	bj, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(aj) == string(bj)
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// FormatConfigChanges renders all ConfigChange entries into concise
// human-readable text suitable for a confirmation prompt, masking secret-looking
// string values and showing every changed field without truncating the list.
func FormatConfigChanges(changes []ConfigChange) string {
	if len(changes) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(changes))
	for _, c := range changes {
		newText := formatConfigValue(c.Key, c.New)
		if c.HasOld {
			oldText := formatConfigValue(c.Key, c.Old)
			diffNote := formatSliceReplacementNote(c.Key, c.Old, c.New)
			if diffNote == "" {
				diffNote = formatStringChangedSpanNote(c.Key, c.Old, c.New)
			}
			parts = append(parts, fmt.Sprintf("%s: %s -> %s%s", c.Key, oldText, newText, diffNote))
		} else {
			parts = append(parts, fmt.Sprintf("%s: %s", c.Key, newText))
		}
	}
	return strings.Join(parts, ", ")
}

func formatStringChangedSpanNote(key string, oldVal, newVal any) string {
	if isSecretConfigKey(key) {
		return ""
	}
	oldStr, okOld := oldVal.(string)
	newStr, okNew := newVal.(string)
	if !okOld || !okNew || oldStr == newStr {
		return ""
	}
	if shouldSanitizePromptURL(key, oldStr) || shouldSanitizePromptURL(key, newStr) {
		return ""
	}
	oldRunes := []rune(oldStr)
	newRunes := []rune(newStr)
	if len(oldRunes) <= 120 && len(newRunes) <= 120 {
		return ""
	}
	diffAt := 0
	minLen := min(len(oldRunes), len(newRunes))
	for diffAt < minLen && oldRunes[diffAt] == newRunes[diffAt] {
		diffAt++
	}
	spanAt := func(rs []rune, start int) string {
		if start >= len(rs) {
			return "(end)"
		}
		from := max(0, start-8)
		to := min(len(rs), start+32)
		prefix := ""
		if from > 0 {
			prefix = "…"
		}
		suffix := ""
		if to < len(rs) {
			suffix = "…"
		}
		return fmt.Sprintf("%q", prefix+string(rs[from:to])+suffix)
	}
	return fmt.Sprintf(" (changed at char %d: %s -> %s)", diffAt+1, spanAt(oldRunes, diffAt), spanAt(newRunes, diffAt))
}

func formatSliceReplacementNote(key string, oldVal, newVal any) string {
	if isSecretConfigKey(key) {
		return ""
	}
	if oldMap, okOld := oldVal.(map[string]any); okOld {
		if newMap, okNew := newVal.(map[string]any); okNew && len(newMap) == 0 && len(oldMap) > 0 {
			return fmt.Sprintf(" (replaces whole object: %d fields -> 0)", len(oldMap))
		}
	}
	oldItems, okOld := scalarSliceItems(key, oldVal)
	newItems, okNew := scalarSliceItems(key, newVal)
	if !okOld || !okNew {
		oldLen, oldIsSlice := rawSliceLen(oldVal)
		newLen, newIsSlice := rawSliceLen(newVal)
		if oldIsSlice && newIsSlice {
			if strings.EqualFold(key, "TypeOptions") && newLen > 0 {
				return fmt.Sprintf(" (merged by Type: %d entries -> %d)", oldLen, newLen)
			}
			return fmt.Sprintf(" (replaces whole list: %d items -> %d)", oldLen, newLen)
		}
		return ""
	}
	oldSet := make(map[string]bool, len(oldItems))
	for _, s := range oldItems {
		oldSet[s] = true
	}
	newSet := make(map[string]bool, len(newItems))
	for _, s := range newItems {
		newSet[s] = true
	}
	var added, removed []string
	seenAdded := make(map[string]bool)
	for _, s := range newItems {
		if !oldSet[s] && !seenAdded[s] {
			seenAdded[s] = true
			added = append(added, s)
		}
	}
	seenRemoved := make(map[string]bool)
	for _, s := range oldItems {
		if !newSet[s] && !seenRemoved[s] {
			seenRemoved[s] = true
			removed = append(removed, s)
		}
	}
	var clauses []string
	clauses = append(clauses, "replaces whole list")
	if len(added) > 0 {
		clauses = append(clauses, "added: "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		clauses = append(clauses, "removed: "+strings.Join(removed, ", "))
	}
	return " (" + strings.Join(clauses, "; ") + ")"
}

func rawSliceLen(v any) (int, bool) {
	switch val := v.(type) {
	case []any:
		return len(val), true
	case []string:
		return len(val), true
	case []map[string]any:
		return len(val), true
	default:
		return 0, false
	}
}

func scalarSliceItems(key string, v any) ([]string, bool) {
	var raw []any
	switch val := v.(type) {
	case []any:
		raw = val
	case []string:
		raw = make([]any, len(val))
		for i, s := range val {
			raw[i] = s
		}
	default:
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		switch s := item.(type) {
		case string:
			if shouldSanitizePromptURL(key, s) {
				out = append(out, fmt.Sprintf("%q", sanitizePromptURL(s)))
			} else {
				out = append(out, formatPromptString(key, s, 80))
			}
		case bool, float64, int, int64:
			out = append(out, fmt.Sprintf("%v", s))
		default:
			return nil, false
		}
	}
	return out, true
}

func formatConfigValue(key string, v any) string {
	if v == nil {
		return "null"
	}
	if isSecretConfigKey(key) {
		switch val := v.(type) {
		case string:
			if val == "" {
				return `""`
			}
		case []any:
			if len(val) == 0 {
				return "[]"
			}
		case []string:
			if len(val) == 0 {
				return "[]"
			}
		case map[string]any:
			if len(val) == 0 {
				return "{}"
			}
		}
		return "(hidden)"
	}
	switch val := v.(type) {
	case bool:
		if val {
			return "true"
		}
		return "false"
	case string:
		return formatPromptString(key, val, 120)
	case []any:
		return formatConfigSlice(key, val)
	case []string:
		anySlice := make([]any, len(val))
		for i, s := range val {
			anySlice[i] = s
		}
		return formatConfigSlice(key, anySlice)
	case map[string]any:
		if len(val) == 0 {
			return "{}"
		}
		if len(val) == 1 {
			return "1 field"
		}
		return fmt.Sprintf("%d fields", len(val))
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprintf("%v", val)
		}
		return string(b)
	}
}

func formatPromptString(key, val string, maxRunes int) string {
	if shouldSanitizePromptURL(key, val) {
		return fmt.Sprintf("%q", sanitizePromptURL(val))
	}
	if len([]rune(val)) > maxRunes {
		return fmt.Sprintf("%q", Truncate(val, maxRunes)+"…")
	}
	return fmt.Sprintf("%q", val)
}

func formatConfigSlice(key string, items []any) string {
	if len(items) == 0 {
		return "[]"
	}
	if len(items) <= 20 {
		if scalars, ok := scalarSliceItems(key, items); ok {
			return "[" + strings.Join(scalars, ", ") + "]"
		}
	}
	if len(items) == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", len(items))
}

// RedactedValue is what RedactSecrets writes in place of a secret.
const RedactedValue = "(redacted)"

// RedactSecrets replaces, in place and at any depth, the value of every key
// that names a secret (isSecretConfigKey) with RedactedValue. An empty string,
// an empty list, and null stay as they are, so a reader can still tell that no
// secret is set, and booleans and numbers stay because a key such as
// RequireToken is a setting, not a secret.
func RedactSecrets(v any) {
	_ = RedactSecretsWithKeys(v)
}

// RedactSecretsWithKeys redacts secret-looking fields in place like RedactSecrets
// and returns the sorted dotted paths of keys whose non-empty values were redacted.
func RedactSecretsWithKeys(v any) []string {
	var keys []string
	redactSecretsCollect("", v, &keys)
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	out := keys[:0]
	for _, k := range keys {
		if len(out) == 0 || out[len(out)-1] != k {
			out = append(out, k)
		}
	}
	return out
}

func redactSecretsCollect(prefix string, v any, keys *[]string) {
	switch val := v.(type) {
	case map[string]any:
		for k, item := range val {
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			if isSecretConfigKey(k) {
				switch s := item.(type) {
				case string:
					if s != "" {
						val[k] = RedactedValue
						*keys = append(*keys, full)
					}
					continue
				case []any:
					if len(s) > 0 {
						val[k] = RedactedValue
						*keys = append(*keys, full)
					}
					continue
				case map[string]any:
					if len(s) > 0 {
						val[k] = RedactedValue
						*keys = append(*keys, full)
					}
					continue
				}
			}
			redactSecretsCollect(full, item, keys)
		}
	case []any:
		for _, item := range val {
			redactSecretsCollect(prefix, item, keys)
		}
	}
}

// FindRedactedPlaceholderPaths returns the sorted dotted paths of any entries in
// patch whose value equals RedactedValue ("(redacted)").
func FindRedactedPlaceholderPaths(v any) []string {
	var paths []string
	collectRedactedPaths("", v, &paths)
	sort.Strings(paths)
	return paths
}

func collectRedactedPaths(prefix string, v any, paths *[]string) {
	switch val := v.(type) {
	case map[string]any:
		for k, item := range val {
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			if s, ok := item.(string); ok && strings.TrimSpace(s) == RedactedValue {
				*paths = append(*paths, full)
				continue
			}
			collectRedactedPaths(full, item, paths)
		}
	case []any:
		for i, item := range val {
			elem := fmt.Sprintf("%s[%d]", prefix, i)
			if s, ok := item.(string); ok && strings.TrimSpace(s) == RedactedValue {
				*paths = append(*paths, elem)
				continue
			}
			collectRedactedPaths(elem, item, paths)
		}
	}
}

func isSecretConfigKey(key string) bool {
	lower := strings.ToLower(key)
	if idx := strings.LastIndexByte(lower, '.'); idx >= 0 {
		lower = lower[idx+1:]
	}
	for _, marker := range []string{
		"password", "passwd", "secret", "token", "apikey", "api_key", "passphrase",
		"credential", "cookie", "privatekey", "private_key", "encryptionkey", "signingkey", "streamkey", "accesskey", "authkey",
		"connectionstring", "connection_string",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isURLConfigKey(key string) bool {
	lower := strings.ToLower(key)
	return strings.HasSuffix(lower, "url") || strings.HasSuffix(lower, "uri")
}

func shouldSanitizePromptURL(key, val string) bool {
	if !strings.Contains(val, "://") {
		return false
	}
	if isURLConfigKey(key) {
		return true
	}
	u, err := url.Parse(val)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	return u.User != nil || u.RawQuery != "" || u.Fragment != ""
}

func sanitizePromptURL(raw string) string {
	return sanitizeURLOrigin(raw, "/…", "(URL)", false)
}
